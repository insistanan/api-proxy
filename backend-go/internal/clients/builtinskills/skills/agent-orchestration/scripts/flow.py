"""本机协作协议 v2。运行库由网关初始化，Skill 不建表、不执行迁移。"""
import argparse
from contextlib import ExitStack, contextmanager
import errno
import hashlib
import http.client
import json
from pathlib import Path
import secrets
import sqlite3
import sys
import time

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from opencode_driver import MessageNotFound, OpenCode, PromptRejected, Uncertain, current_session


RUNTIME = Path.home() / '.api-proxy' / 'agent-flow' / 'runtime.db'


def open_db():
    db = sqlite3.connect(RUNTIME.as_uri() + '?mode=rw', uri=True, timeout=5)
    db.row_factory = sqlite3.Row
    db.execute('PRAGMA foreign_keys=ON')
    if db.execute('SELECT version FROM flow_runtime').fetchone()[0] != 2:
        raise Uncertain('编排协议不兼容，请同步内置 Skill')
    return db


def turn(db, key):
    row = db.execute('SELECT * FROM flow_turns WHERE id=?', (key,)).fetchone()
    if not row:
        raise Uncertain('未找到当前执行记录')
    return row


def settle(db, key, phase, reason, end_idle):
    with db:
        result = db.execute('''UPDATE flow_turns SET phase=?,reason=?,dirty=1 WHERE id=?
                               AND phase IN ('sending','running','unknown')
                               AND (?<>'running' OR (phase='running' AND intent='' AND reason<>?))''',
                            (phase, reason, key, phase, reason))
        if result.rowcount and end_idle:
            db.execute('UPDATE flow_turn_boundaries SET end_idle=? WHERE turn_id=?', (end_idle, key))


def resume_boundary(db, key, request):
    if not request['previous']:
        return ''
    # 同一会话可能在没有新用户消息时执行过别的操作，不能把那次结束标记当成本轮的起点。
    row = db.execute('''SELECT b.end_idle FROM flow_turn_boundaries b JOIN flow_turns t ON t.id=b.turn_id
                        WHERE t.run_id=(SELECT run_id FROM flow_turns WHERE id=?)
                        AND t.session_id=? AND t.message_id=?''',
                     (key, request['session'], request['previous'])).fetchone()
    if not row or not row['end_idle']:
        raise Uncertain('缺少上一轮的结束标记，不能续接原生会话')
    return row['end_idle']


def owns_control(db, key, revision):
    # 发送期间由派发者接手控制。网关另行下达中断后，只有最新一次尝试可以操作原生会话。
    return db.execute('''SELECT 1 FROM flow_turns t LEFT JOIN flow_control_attempts c ON c.turn_id=t.id
                         WHERE t.id=? AND t.intent<>'' AND t.phase IN ('sending','running','unknown')
                         AND (c.revision IS NULL OR c.revision=?)''', (key, revision)).fetchone() is not None


def recall_pending(db, driver, key, message, revision):
    # 先记录确实见过此排队项。即使 DELETE 回包丢失，重启后也能只读核对撤回结果。
    with db:
        recorded = db.execute("""UPDATE flow_turn_boundaries SET recall_requested=1 WHERE turn_id=?
                                 AND delivery_confirmed=0 AND EXISTS (SELECT 1 FROM flow_turns WHERE id=? AND message_id=?
                                             AND phase IN ('sending','unknown') AND intent<>''
                                             AND report='' AND progress='')
                                 AND NOT EXISTS (SELECT 1 FROM flow_control_attempts
                                                 WHERE turn_id=? AND revision>?)""",
                              (key, key, message, key, revision))
    if recorded.rowcount and owns_control(db, key, revision):
        driver.cancel_pending(message)


def reconcile_recall(db, driver, key, message, previous, revision, deadline):
    boundary = db.execute('''SELECT previous_idle FROM flow_turn_boundaries
                             WHERE turn_id=? AND recall_requested=1''', (key,)).fetchone()
    if not boundary:
        raise Uncertain('未确认本轮输入是否投递，请核对原生会话')
    while (status := driver.cancellation_status(message, previous, boundary[0])) == 'waiting':
        if time.monotonic() >= deadline:
            raise Uncertain('尚未确认排队输入已撤回，请核对原生会话')
        time.sleep(0.25)
    if status == 'delivered':
        driver.target_user(message)
        return False
    if status != 'cancelled':
        raise Uncertain('无法确认排队输入的撤回结果')
    with db:
        db.execute("""UPDATE flow_turns SET phase='unsent',dirty=1,reason=? WHERE id=? AND message_id=?
                      AND phase IN ('sending','unknown') AND intent<>'' AND report='' AND progress=''
                      AND EXISTS (SELECT 1 FROM flow_turn_boundaries
                                  WHERE turn_id=flow_turns.id AND recall_requested=1 AND delivery_confirmed=0)
                      AND NOT EXISTS (SELECT 1 FROM flow_control_attempts
                                      WHERE turn_id=flow_turns.id AND revision>?)""",
                   ('已撤回尚未投递的输入', key, message, revision))
    return True


def confirm_delivery(db, driver, key, message, previous, can_cancel, revision, inspect_only=False):
    # 排队成功不代表已开始执行。只在投递窗口内复核队列，执行中改用阻塞等待。
    deadline = time.monotonic() + (0 if inspect_only else 10)
    while driver.queued(message):
        if inspect_only:
            return None
        row = turn(db, key)
        if row['phase'] not in ('sending', 'unknown'):
            return None
        if can_cancel and row['intent']:
            recall_pending(db, driver, key, message, revision)
            break
        if time.monotonic() >= deadline:
            raise Uncertain('消息仍在排队，请在原生客户端核对')
        time.sleep(0.25)
    try:
        driver.target_user(message)
    except MessageNotFound:
        if reconcile_recall(db, driver, key, message, previous, revision, deadline):
            return None
    with db:
        # 单次核对也可能先看到实际投递。即使持续监督随后失联，也不能再按未投递结算。
        db.execute('''UPDATE flow_turn_boundaries SET delivery_confirmed=1,recall_requested=0
                      WHERE turn_id=? AND delivery_confirmed=0''', (key,))
        row = turn(db, key)
        if row['phase'] not in ('sending', 'unknown'):
            return None
        # 单次核对只登记终态，不能将无人监督的轮次标为运行中，也不能抢走中断权。
        if inspect_only or (row['intent'] and not can_cancel):
            return row['intent']
        changed = db.execute("""UPDATE flow_turns SET phase='running',dirty=1,reason='' WHERE id=?
                                AND message_id=? AND phase IN ('sending','unknown') AND (intent='' OR ?)
                                AND NOT EXISTS (SELECT 1 FROM flow_control_attempts
                                                WHERE turn_id=flow_turns.id AND revision>?)""",
                             (key, message, can_cancel, revision))
        return row['intent'] if changed.rowcount else None


@contextmanager
def preparation_lock(db, key):
    # 每轮仅占一个字节，关闭句柄即释放。不锁工作区、不跨网络请求持有 SQLite 写事务。
    slot = db.execute('SELECT rowid FROM flow_turns WHERE id=?', (key,)).fetchone()[0]
    with RUNTIME.with_name('preparation.lock').open('a+b', buffering=0) as lock:
        lock.seek(slot)
        try:
            if sys.platform == 'win32':
                import msvcrt
                msvcrt.locking(lock.fileno(), msvcrt.LK_NBLCK, 1)
            else:
                import fcntl
                fcntl.lockf(lock, fcntl.LOCK_EX | fcntl.LOCK_NB, 1, slot)
        except OSError as exc:
            if exc.errno not in (errno.EACCES, errno.EAGAIN):
                raise
            yield False
        else:
            yield True


def reconcile_preparation(db, key, inspect_only):
    # 重启观察者等到派发者交还准备权；手动单次核对不等待。锁不能证明原生对话已结束。
    while turn(db, key)['phase'] == 'starting':
        with preparation_lock(db, key) as acquired:
            if acquired:
                with db:
                    db.execute("""UPDATE flow_turns SET phase='unsent',dirty=1,reason=?
                                  WHERE id=? AND phase='starting' AND intent<>'' """,
                               ('派发准备已终止，输入尚未发送', key))
                return
        if inspect_only:
            return
        time.sleep(0.5)


def prepare_input(db, key, request):
    def require_start(created_session=None):
        if created_session:
            # 创建期间收到暂停也要保留原会话，继续时不要再建一条。
            with db:
                db.execute("""UPDATE flow_turns SET session_id=?,dirty=1
                              WHERE id=? AND phase='starting' AND session_id='' """, (created_session, key))
        row = turn(db, key)
        if row['phase'] != 'starting' or row['intent']:
            raise Uncertain('已取消派发，输入尚未发送')

    with preparation_lock(db, key) as acquired:
        if not acquired:
            raise Uncertain('无法取得会话准备权，输入尚未发送')
        require_start()
        previous_idle = resume_boundary(db, key, request)
        driver = OpenCode(ensure=True)
        payload = driver.prepare(request, previous_idle, require_start)
        with db:
            # 取得发送权与提交消息 ID 是同一个事务。
            if not db.execute("""UPDATE flow_turns SET message_id=?,phase='sending',dirty=1
                                 WHERE id=? AND session_id=? AND phase='starting' AND intent='' """,
                              (payload['id'], key, driver.session)).rowcount:
                raise Uncertain('已取消派发，输入尚未发送')
            db.execute('INSERT INTO flow_turn_boundaries(turn_id,previous_idle) VALUES (?,?)', (key, previous_idle))
        return driver, payload


def record_rejection(db, key, message, revision, reason):
    with db:
        # 拒绝响应可能晚于另一个观察者。先核对写入权，再在同一事务内排除相反证据。
        changed = db.execute("""UPDATE flow_turns SET phase='unknown',dirty=1,reason=?
                                WHERE id=? AND message_id=? AND phase IN ('sending','unknown')
                                AND NOT EXISTS (SELECT 1 FROM flow_control_attempts
                                                WHERE turn_id=flow_turns.id AND revision>?)""",
                             ('输入拒绝响应与投递记录不一致，请核对原生会话', key, message, revision))
        if changed.rowcount:
            db.execute("""UPDATE flow_turns SET phase='unsent',reason=? WHERE id=? AND report='' AND progress=''
                          AND EXISTS (SELECT 1 FROM flow_turn_boundaries WHERE turn_id=flow_turns.id
                                      AND delivery_confirmed=0 AND recall_requested=0)""", (reason, key))


def supervise(db, action, request):
    key, revision = request['id'], request['revision']
    dispatch = action in ('start-turn', 'resume-turn')
    try:
        if dispatch:
            with db:
                if not db.execute("UPDATE flow_turns SET phase='starting' WHERE id=? AND phase='reserved' AND intent=''",
                                  (key,)).rowcount:
                    return
            driver, payload = prepare_input(db, key, request)
            try:
                driver.send(payload)
            except PromptRejected as exc:
                record_rejection(db, key, payload['id'], revision, str(exc))
                return
        else:
            row = turn(db, key)
            phase = row['phase']
            if phase == 'starting' and row['intent'] and action == 'observe':
                return reconcile_preparation(db, key, request['inspectOnly'])
            if phase not in ('sending', 'running', 'unknown'):
                return
            driver = OpenCode()
        row = turn(db, key)
        if row['phase'] not in ('running', 'sending', 'unknown'):
            return
        driver.bind(row['session_id'])
        intent = row['intent']
        if row['phase'] != 'running':
            intent = confirm_delivery(db, driver, key, row['message_id'], request['previous'],
                                      dispatch or action == 'interrupt', revision, request['inspectOnly'])
            if intent is None:
                return
        elif dispatch:
            # 已有监督者取得投递确认权，只有它能处理投递前提交的中断意图。
            return
        boundary = db.execute('SELECT previous_idle FROM flow_turn_boundaries WHERE turn_id=?', (key,)).fetchone()
        if not boundary:
            raise Uncertain('缺少本轮对话的原生边界，无法核对')
        if action == 'interrupt' or (dispatch and intent):
            if not intent:
                raise Uncertain('未收到中断指令')
            driver.interrupt(row['message_id'], boundary[0], lambda: owns_control(db, key, revision))

        def on_running(reason):
            # 迟到的等待状态不得覆盖未确认的中断结果。
            with db:
                db.execute("""UPDATE flow_turns SET dirty=1,reason=? WHERE id=? AND phase='running'
                              AND intent='' AND (reason<>? OR ?)""", (reason, key, reason, action == 'observe'))

        checking_control = action == 'observe' and bool(intent)
        outcome, reason, end_idle = driver.observe(row['message_id'], boundary[0],
                                                   request['inspectOnly'] or checking_control, on_running)
        if checking_control and outcome == 'running':
            raise Uncertain('尚未确认本轮停止，请核对原生会话后重试控制')
        settle(db, key, outcome, reason, end_idle)
    except Exception as exc:
        # 不将原生响应、提示词或连接信息写入诊断记录。
        reason = str(exc) if isinstance(exc, Uncertain) else f'无法确认客户端结果（{type(exc).__name__}）'
        with db:
            # 观察者无法取得准备锁时，只登记原因，不能代替派发者释放会话。
            db.execute('''UPDATE flow_turns SET phase=CASE WHEN phase='starting' AND NOT ? THEN phase
                              WHEN phase IN ('reserved','starting') THEN 'unsent' ELSE 'unknown' END,
                              reason=?,dirty=1 WHERE id=?
                              AND (phase IN ('running','unknown') OR (phase='sending' AND NOT ?)
                                   OR (phase IN ('reserved','starting') AND ?)
                                   OR (phase='starting' AND intent<>'' AND ?))
                              AND NOT EXISTS (SELECT 1 FROM flow_control_attempts
                                              WHERE turn_id=flow_turns.id AND revision>?)''',
                       (dispatch, reason, key, request['inspectOnly'], dispatch, action == 'observe', revision))


def stage_images(driver, files, key, cleanup):
    # 接入队列只传摘要，不把图片或原生 URI 写入 SQLite。网关验证后再纳入正式附件。
    hashes = []
    missing = 0
    images = [file for file in files if file.get('mime', '').startswith('image/')]
    for file in images[:8]:
        try:
            data = driver.read_image(file)
            digest = hashlib.sha256(data).hexdigest()
            if digest in hashes:
                continue
            path = RUNTIME.parent / f'.join-{key}-{digest}'
            with path.open('xb') as out:
                cleanup.callback(path.unlink, missing_ok=True)
                out.write(data)
            hashes.append(digest)
        except (Uncertain, OSError, ValueError, http.client.HTTPException):
            # 原生模型已收到输入，预览失败不能阻断接入，也不能重发原消息。
            missing += 1
    return hashes, missing + max(0, len(images) - 8)


def attach(db, title, followups):
    driver = OpenCode()
    info, files = driver.join()
    if db.execute('SELECT 1 FROM flow_turns WHERE session_id=? AND message_id=?',
                  (info['sessionId'], info['messageId'])).fetchone():
        raise Uncertain('当前输入已登记过受管轮次，请核对运行监控')
    key = 'skill-' + secrets.token_hex(12)
    with ExitStack() as cleanup:
        hashes, missing = stage_images(driver, files, key, cleanup)
        if files and (not driver.active() or driver.first_idle(info['messageId'], info['previousIdle'])):
            raise Uncertain('获取附件期间原生轮次已结束，未登记任务')
        driver.verify_user(info['messageId'])
        payload = dict(info, title=title, followups=followups, script=str(Path(__file__).resolve()),
                       imageHashes=hashes, missingImages=missing)
        return submit_join(db, key, payload)


def submit_join(db, key, payload):
    with db:
        db.execute('INSERT INTO flow_joins(id,payload,expires) VALUES(?,?,?)',
                   (key, json.dumps(payload, ensure_ascii=False), int(time.time()*1000)+15000))
    deadline = time.monotonic() + 16
    while True:
        with db:
            row = db.execute('SELECT error FROM flow_joins WHERE id=?', (key,)).fetchone()
            if not row:
                joined = db.execute('''SELECT t.id,j.state FROM flow_turns t JOIN flow_jobs j ON j.run_id=t.run_id
                                       WHERE t.run_id=? AND t.message_id=?''', (key, payload['messageId'])).fetchone()
                if not joined:
                    raise Uncertain('接入请求已失效，请核对运行列表')
                first = json.loads(joined['state'])['steps'][0]
                return {'runId': key, 'turn': joined['id'], 'missingImages': first.get('missingImages', 0)}
            if row['error'] or time.monotonic() >= deadline:
                if db.execute('DELETE FROM flow_joins WHERE id=?', (key,)).rowcount:
                    break
        time.sleep(0.4)
    raise Uncertain(row['error'] or '网关未确认接入，请检查网关后再开始任务')


def report(db, args):
    session = current_session()
    row = db.execute('''SELECT t.*, b.previous_idle FROM flow_turns t
                        LEFT JOIN flow_turn_boundaries b ON b.turn_id=t.id
                        WHERE session_id=? AND phase IN ('reserved','starting','sending','running','unknown')''',
                     (session,)).fetchone()
    connecting = args.command in ('connect', 'start')
    if not row:
        if connecting:
            followups = [{'model': model, 'task': task} for model, task in args.next]
            joined = attach(db, args.title, followups)
            # 等待准入期间可能已收到控制指令或新的用户输入，返回前再核对本轮。
            status = report(db, argparse.Namespace(command='status'))
            if status['intent'] or status['report']:
                raise Uncertain('接入后已收到控制指令或已有反馈，请停止操作并核对运行监控')
            if joined['turn'] != status['turn']:
                raise Uncertain('接入后当前轮次已变化，请核对运行监控')
            return dict(status, sessionId=session, registered=True, followups=followups, missingImages=joined['missingImages'])
        raise Uncertain('当前会话没有受管轮次；用户主动接入请使用 connect')
    if row['phase'] in ('reserved', 'starting') or row['previous_idle'] is None or not row['message_id']:
        raise Uncertain('当前会话正在准备或缺少轮次边界，请核对运行监控')
    if not connecting and args.command != 'status' and args.turn != row['id']:
        raise Uncertain('此反馈不属于当前轮次')
    driver = OpenCode()
    driver.bind(session)
    if not driver.active() or driver.first_idle(row['message_id'], row['previous_idle']):
        raise Uncertain('当前轮次已结束或无法确认')
    driver.verify_user(row['message_id'])
    if connecting or args.command == 'status':
        if connecting and args.next:
            raise Uncertain('当前轮次已有执行计划，不能追加或重复登记接力任务，请核对运行监控')
        current = turn(db, row['id'])
        if current['phase'] not in ('sending', 'running', 'unknown'):
            raise Uncertain('当前轮次已结束，请核对运行监控')
        if connecting and (current['intent'] or current['report']):
            raise Uncertain('当前轮次已提交反馈或收到控制指令，请停止操作并核对运行监控')
        return {'turn': row['id'], 'runId': row['run_id'], 'nodeId': row['node_id'],
                'phase': current['phase'], 'intent': current['intent'], 'report': current['report']}
    text = args.text.strip()
    kind = {'finish': 'completed', 'fail': 'failed', 'decision': 'decision_needed', 'progress': ''}[args.command]
    if not text or '\0' in text:
        raise Uncertain('请提供有效反馈')
    if args.command == 'decision':
        options = [{'id': f'{chr(65+i)}{i+1}', 'label': opt} for i, opt in enumerate(args.option)]
        if len(options) > 10 or any(not opt.strip() or '\0' in opt for opt in args.option):
            raise Uncertain('最多提供 10 个选项，选项不能为空或包含空字符')
        text = json.dumps({'question': text, 'options': options}, ensure_ascii=False)
    if len(text.encode()) > 65536:
        raise Uncertain('反馈不能超过 64 KiB')
    with db:
        result = db.execute('''UPDATE flow_turns SET report=?, detail=?,
                         progress=CASE WHEN ?='' THEN ? ELSE progress END,dirty=1
                         WHERE id=? AND phase IN ('sending','running','unknown') AND report='' AND intent='' ''',
                            (kind, text if kind else '', kind, text, row['id']))
        if not result.rowcount:
            raise Uncertain('本轮已结束、已提交或收到控制指令，请停止操作')
    return {'saved': True, 'runId': row['run_id']}


def main():
    parser = argparse.ArgumentParser()
    sub = parser.add_subparsers(dest='command', required=True)
    connect = sub.add_parser('connect', aliases=['start'])
    connect.add_argument('--title', default='原生会话任务')
    connect.add_argument('--prompt', help='兼容旧版 start；以当前原生用户输入为准')
    connect.add_argument('--next', nargs=2, action='append', default=[], metavar=('MODEL', 'TASK'))
    sub.add_parser('status')
    for command in ('progress', 'decision', 'finish', 'fail'):
        item = sub.add_parser(command)
        item.add_argument('--turn', required=True)
        item.add_argument('--text', required=True)
        if command == 'decision':
            item.add_argument('--option', action='append', default=[])
    actions = ('start-turn', 'resume-turn', 'observe', 'interrupt')
    for action in actions:
        sub.add_parser(action)
    args = parser.parse_args()
    db = open_db()
    try:
        if args.command in actions:
            return supervise(db, args.command, json.load(sys.stdin))
        result = report(db, args)
        print(json.dumps(result, ensure_ascii=False))
    finally:
        db.close()


if __name__ == '__main__':
    # Windows 的管道可能默认使用本机代码页，OpenCode 按 UTF-8 读取命令结果和错误。
    sys.stdout.reconfigure(encoding='utf-8')
    sys.stderr.reconfigure(encoding='utf-8')
    try:
        main()
    except (Uncertain, OSError, sqlite3.Error, ValueError) as error:
        sys.exit(f'智能体编排失败：{error}')
