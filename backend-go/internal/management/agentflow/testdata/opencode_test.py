"""由 driver_test.go 传入临时运行库。模拟原生 API 的响应，不访问本机服务。"""
import base64
from contextlib import closing, ExitStack
import hashlib
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch
from urllib.parse import parse_qs, urlsplit

SCRIPTS = Path(__file__).resolve().parents[3] / 'clients/builtinskills/skills/agent-orchestration/scripts'
sys.path.insert(0, str(SCRIPTS))
import flow
from opencode_driver import MessageNotFound, OpenCode, Uncertain


class OpenCodeTest(unittest.TestCase):
    def setUp(self):
        self.driver = OpenCode.__new__(OpenCode)
        self.driver.bind('ses_a')
        self.driver.call = Mock(side_effect=self.respond)
        self.user = {'id': 'msg_target', 'type': 'user', 'time': {'created': 20}}
        self.before = {'id': 'msg_before', 'time': {'created': 10}}
        self.end = {'id': 'msg_end', 'time': {'created': 30}, 'outcome': 'interrupted'}
        self.latest_user = self.user
        self.markers = [self.before]
        self.queue = []
        self.active = True
        self.posts = []

    def respond(self, path, method='GET', data=None, **kwargs):
        url = urlsplit(path)
        if method != 'GET':
            self.posts.append((method, url.path))
            if url.path == 'session/ses_a/interrupt':
                self.markers.insert(0, self.end)
                self.active = False
                return {'interrupted': True}
            self.fail(f'非预期写入：{method} {url.path}')
        if url.path == 'session/active':
            return {'data': {'ses_a': {'type': 'running'}} if self.active else {}}
        if url.path == 'session/ses_a/message/msg_target':
            return {'data': self.user}
        if url.path == 'session/ses_a/message':
            query = parse_qs(url.query)
            if query.get('type') == ['user']:
                return {'data': [self.latest_user]}
            if 'type' not in query:
                return {'data': [self.end, self.user, self.before]}
            self.assertEqual(query['type'], ['idle'])
            if 'cursor' in query:
                self.assertNotIn('order', query)
                return {'data': self.markers[1:], 'cursor': {}}
            return {'data': self.markers[:1], 'cursor': {'next': 'older'}}
        if url.path == 'session/ses_a/inbox':
            return {'data': self.queue}
        if url.path in ('session/ses_a/permission', 'session/ses_a/form'):
            return {'data': []}
        self.fail(f'非预期读取：{path}')

    def isolated_db(self):
        # 在临时库的副本中派发，避免影响 Go 侧的中断断言。
        db = sqlite3.connect(':memory:')
        self.addCleanup(db.close)
        with closing(flow.open_db()) as source:
            source.backup(db)
        db.row_factory = sqlite3.Row
        db.execute('PRAGMA foreign_keys=ON')
        run = flow.turn(db, TURN)['run_id']
        with db:
            db.execute('DELETE FROM flow_turns WHERE id=?', (TURN,))
        return db, run

    def test_connect_registers_native_input_once_and_reuses_current_turn(self):
        db, original = self.isolated_db()
        self.user['text'] = '@agent-orchestration 先分析 [Image 1]，完成后让 example/review 核对结论'
        data = b'mocked image bytes'
        digest = hashlib.sha256(data).hexdigest()
        self.user['files'] = [{'mime': 'image/jpeg', 'data': base64.b64encode(data).decode()},
                              {'mime': 'text/plain', 'data': 'ignored'}]
        staged = flow.RUNTIME.parent / f'.join-skill-native-{digest}'
        args = SimpleNamespace(command='connect', title='分析', next=[('example/review', '核对结论')])

        def respond(path):
            if path == 'session/ses_a':
                return {'data': {'location': {'directory': str(SCRIPTS)}, 'model': {'providerID': 'example', 'id': 'chat'}}}
            if path.startswith('skill?'):
                return {'data': [{'id': 'agent-orchestration', 'path': str(SCRIPTS.parent / 'SKILL.md')}]}
            return self.respond(path)

        def accept(_):
            # 模拟网关消费队列，只改临时库，不执行任何原生命令。
            row = db.execute('SELECT id,payload FROM flow_joins').fetchone()
            payload = json.loads(row['payload'])
            self.assertEqual(payload['prompt'], self.user['text'])
            self.assertEqual(payload['imageHashes'], [digest])
            self.assertNotIn('files', payload)
            self.assertEqual(staged.read_bytes(), data)
            self.assertEqual(payload['followups'], [{'model': 'example/review', 'task': '核对结论'}])
            self.assertEqual(payload['model'], 'example/chat')
            self.assertEqual(payload['script'], str((SCRIPTS / 'flow.py').resolve()))
            with db:
                db.execute('DELETE FROM flow_joins WHERE id=?', (row['id'],))
                db.execute("""INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase)
                              VALUES (?,?,'task-1','ses_a','msg_target','running')""", (TURN, run))
                db.execute('INSERT INTO flow_turn_boundaries(turn_id,previous_idle) VALUES (?,?)', (TURN, 'msg_before'))

        self.driver.call.side_effect = respond
        with patch.dict(os.environ, OPENCODE_SESSION_ID='ses_a'), patch.object(flow, 'OpenCode', return_value=self.driver), \
                patch.object(flow.secrets, 'token_hex', return_value='native'), patch.object(flow.time, 'sleep', side_effect=accept) as wait:
            run = 'skill-native'
            with db:
                db.execute('PRAGMA defer_foreign_keys=ON')
                db.execute('UPDATE agent_flow_runs SET id=? WHERE id=?', (run, original))
                db.execute('UPDATE flow_jobs SET run_id=? WHERE run_id=?', (run, original))
            result = flow.report(db, args)
            self.assertTrue(result['registered'])
            self.assertEqual(result['missingImages'], 0)
            self.assertFalse(staged.exists())
            self.assertEqual((result['turn'], result['runId']), (TURN, run))
            with self.assertRaisesRegex(Uncertain, '不能追加'):
                flow.report(db, args)
            args.next = []
            self.assertEqual(flow.report(db, args)['turn'], TURN)
            db.execute("UPDATE flow_turns SET intent='stop' WHERE id=?", (TURN,))
            with self.assertRaisesRegex(Uncertain, '控制指令'):
                flow.report(db, args)
            db.execute("UPDATE flow_turns SET phase='succeeded' WHERE id=?", (TURN,))
            with self.assertRaisesRegex(Uncertain, '已登记'):
                flow.report(db, args)
            wait.assert_called_once()
        self.assertEqual(self.posts, [])

    def test_native_media_response_is_binary_and_bounded(self):
        data = b'\x89PNG\r\n\x1a\n'
        digest = hashlib.sha256(data).hexdigest()
        del self.driver.call
        self.driver.host, self.driver.port, self.driver.headers = 'localhost', 1, {}
        with patch('http.client.HTTPConnection') as connection:
            response = connection.return_value.getresponse.return_value
            response.status = 200
            response.read.return_value = data
            file = {'mime': 'image/png', 'uri': 'media:' + digest}
            self.assertEqual(self.driver.read_image(file), data)
            connection.return_value.request.assert_called_once_with('GET', '/api/experimental/media/' + digest, None, {})
            response.read.assert_called_once_with(10 * 1024 * 1024 + 1)
            connection.return_value.close.assert_called_once()

    def test_native_images_only_fetch_verified_local_media(self):
        data = b'mocked media bytes'
        digest = hashlib.sha256(data).hexdigest()
        self.driver.call.side_effect = None
        self.driver.call.return_value = data
        valid = {'mime': 'image/png', 'uri': 'media:' + digest}
        files = [valid, valid, dict(valid, uri='media:' + '0' * 64), dict(valid, uri='file:///secret'),
                 dict(valid, uri='https://example.invalid/image'), {'mime': 'image/jpeg', 'data': '**'},
                 {'mime': 'image/gif', 'data': 'AAAA'}, {'mime': 'text/plain'}, valid, valid]
        with ExitStack() as cleanup:
            hashes, missing = flow.stage_images(self.driver, files, 'mock-media', cleanup)
            self.assertEqual(hashes, [digest])
            self.assertEqual(missing, 6)
            path = flow.RUNTIME.parent / f'.join-mock-media-{digest}'
            self.assertEqual(path.read_bytes(), data)
        self.assertFalse(path.exists())
        self.assertEqual(self.driver.call.call_count, 4)
        self.driver.call.assert_any_call('experimental/media/' + digest, timeout=3)

    def test_connect_does_not_create_on_uncertain_or_managed_input(self):
        db, run = self.isolated_db()
        args = SimpleNamespace(command='connect', title='分析', next=[])
        with patch.dict(os.environ, OPENCODE_SESSION_ID='ses_a'), patch.object(flow, 'OpenCode', return_value=self.driver):
            self.driver.call.side_effect = Uncertain('查询失败')
            with self.assertRaisesRegex(Uncertain, '查询失败'):
                flow.report(db, args)
            self.driver.call.side_effect = lambda path: ({'data': {'model': {'id': 'm'}}}
                                                        if path == 'session/ses_a' else self.respond(path))
            for message, text in [('msg_apxf_abc', '@agent-orchestration 分析'), ('msg_target', '普通请求')]:
                self.user.update(id=message, text=text)
                with self.assertRaisesRegex(Uncertain, '主动接入请求'):
                    flow.report(db, args)
            db.execute("""INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase)
                          VALUES (?,?,'task-1','ses_a','','starting')""", (TURN, run))
            with self.assertRaisesRegex(Uncertain, '准备'):
                flow.report(db, args)
            self.assertIsNone(db.execute('SELECT id FROM flow_joins').fetchone())

    def test_loaded_skill_requires_verified_path_and_id(self):
        alternate = SCRIPTS.parent / 'alternate'
        loaded = {'id': 'agent-orchestration', 'path': str(alternate / 'SKILL.md')}
        self.driver.call.side_effect = lambda path: {'data': [loaded]}
        scripts = [str(SCRIPTS / 'flow.py')]
        with self.assertRaisesRegex(Uncertain, '未加载'):
            self.driver.loaded_skill('?location', scripts)
        scripts.append(str(alternate / 'scripts' / 'flow.py'))
        self.assertEqual(self.driver.loaded_skill('?location', scripts), loaded)
        loaded['id'] = 'other'
        with self.assertRaisesRegex(Uncertain, '未加载'):
            self.driver.loaded_skill('?location', scripts)

    def test_native_cli_errors_use_utf8_even_with_legacy_pipe_encoding(self):
        home = str(flow.RUNTIME.parent)
        env = dict(os.environ, HOME=home, USERPROFILE=home, PYTHONIOENCODING='ascii', OPENCODE_SESSION_ID='')
        result = subprocess.run([sys.executable, '-B', str(SCRIPTS / 'flow.py'), 'connect'],
                                env=env, capture_output=True, timeout=5)
        self.assertEqual(result.returncode, 1)
        self.assertIn('智能体编排失败', result.stderr.decode('utf-8'))

    def test_pause_during_preparation_prevents_next_native_write(self):
        db, run = self.isolated_db()
        self.active, self.latest_user, self.markers = False, None, []
        model = {'providerID': 'example', 'id': 'chat'}
        request = {'workspace': str(SCRIPTS), 'title': '暂停', 'model': 'example/chat', 'thinking': 'default',
                   'images': [], 'allowModelChange': True, 'allowThinkingChange': False, 'prompt': '任务',
                   'revision': REVISION, 'inspectOnly': False, 'previous': ''}

        def pause():
            with db:
                db.execute("UPDATE flow_turns SET intent='pause' WHERE id=?", (stage,))

        def respond(path, method='GET', data=None, **kwargs):
            if path.startswith('skill?'):
                return {'data': [{'id': 'agent-orchestration', 'name': 'agent-orchestration', 'path': str(SCRIPTS.parent / 'SKILL.md')}]}
            if path.startswith('model?'):
                if stage == 'before_create':
                    pause()
                return {'data': [dict(model, enabled=True, variants=[], capabilities={'tools': True})]}
            if path == 'session' and method == 'POST':
                self.posts.append((method, path))
                pause()
                return {'data': {'id': 'ses_a'}}
            if path == 'session/ses_a':
                pause()
                actual = dict(model, id='previous') if stage == 'before_switch' else model
                return {'data': {'location': {'directory': str(SCRIPTS)}, 'model': actual}}
            return self.respond(path, method, data, **kwargs)

        self.driver.call.side_effect = respond
        for stage in ['before_create', 'during_create', 'before_switch', 'before_send']:
            with self.subTest(stage=stage), patch.object(flow, 'OpenCode', return_value=self.driver):
                self.posts.clear()
                session = '' if stage.endswith('create') else 'ses_a'
                with db:
                    db.execute("""INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase)
                                  VALUES (?,?,'task-1',?,'','reserved')""", (stage, run, session))
                flow.supervise(db, 'resume-turn' if session else 'start-turn', dict(request, id=stage, session=session))
                row = flow.turn(db, stage)
                self.assertEqual((row['intent'], row['phase'], row['message_id']), ('pause', 'unsent', ''), row['reason'])
                self.assertEqual(row['session_id'], '' if stage == 'before_create' else 'ses_a')
                self.assertEqual(self.posts, [('POST', 'session')] if stage == 'during_create' else [])

    def test_preparation_lock_is_exclusive_across_processes(self):
        def probe():
            return subprocess.run([sys.executable, '-I', '-B', '-X', 'utf8', __file__, str(flow.RUNTIME),
                                   TURN, str(REVISION), 'probe-lock'], capture_output=True, check=True,
                                  timeout=5, text=True).stdout.strip()

        with closing(flow.open_db()) as db:
            with flow.preparation_lock(db, TURN) as acquired:
                self.assertTrue(acquired)
                self.assertEqual(probe(), 'busy')
            self.assertEqual(probe(), 'acquired')

    def test_recovery_only_reclaims_abandoned_preparation(self):
        db, run = self.isolated_db()
        with db:
            db.execute("""INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase,intent)
                          VALUES (?,?,'task-1','ses_a','','starting','hold')""", (TURN, run))
        request = {'id': TURN, 'revision': REVISION, 'inspectOnly': False}
        with patch.object(flow, 'OpenCode') as client:
            with patch.object(flow, 'preparation_lock', side_effect=OSError()):
                flow.supervise(db, 'observe', request)
                row = flow.turn(db, TURN)
                self.assertEqual(row['phase'], 'starting')
                self.assertIn('OSError', row['reason'])
            with patch.object(flow, 'preparation_lock') as busy:
                busy.return_value.__enter__.return_value = False
                flow.supervise(db, 'observe', dict(request, inspectOnly=True))
                self.assertEqual(flow.turn(db, TURN)['phase'], 'starting')
                busy.return_value.__enter__.side_effect = [False, True]
                with patch.object(flow.time, 'sleep') as wait:
                    flow.supervise(db, 'observe', request)
                    wait.assert_called_once()
            self.assertEqual(flow.turn(db, TURN)['phase'], 'unsent')
            client.assert_not_called()

    def test_start_and_resume_share_one_session_and_persist_boundaries(self):
        db, run = self.isolated_db()
        self.active, self.latest_user, self.markers = False, None, []
        model = {'providerID': 'example', 'id': 'chat', 'variant': 'high'}
        prompts = []

        def respond(path, method='GET', data=None, **kwargs):
            if path.startswith('skill?'):
                return {'data': [{'id': 'agent-orchestration', 'name': 'agent-orchestration', 'path': str(SCRIPTS.parent / 'SKILL.md')}]}
            if path.startswith('model?'):
                return {'data': [dict(model, enabled=True, variants=[{'id': 'high'}], capabilities={'tools': True})]}
            if path == 'session' and method == 'POST':
                self.posts.append((method, path))
                self.assertEqual(data['model'], model)
                return {'data': {'id': 'ses_a'}}
            if path == 'session/ses_a':
                return {'data': {'location': {'directory': str(SCRIPTS)}, 'model': model}}
            if path == 'session/ses_a/prompt' and method == 'POST':
                self.assertEqual(data['skills'], [{'id': 'agent-orchestration'}])
                self.assertTrue(data['id'].startswith('msg_apxf_'))
                self.assertEqual(data['delivery'], 'queue')
                prompts.append(data['text'])
                self.active = True
                self.latest_user = {'id': data['id'], 'type': 'user', 'time': {'created': 10 * len(prompts)}}
                return {'data': {'id': data['id']}}
            if path == 'experimental/session/ses_a/wait' and method == 'POST':
                status = flow.report(db, SimpleNamespace(command='status'))
                flow.report(db, SimpleNamespace(command='finish', turn=status['turn'], text='交付'))
                self.active = False
                self.markers.insert(0, {'id': 'idle_' + status['turn'], 'time': {'created': 10 * len(prompts) + 1},
                                        'outcome': 'succeeded'})
                return None
            if path.startswith('session/ses_a/message/msg_'):
                return {'data': self.latest_user}
            return self.respond(path, method, data, **kwargs)

        self.driver.call.side_effect = respond
        request = {'workspace': str(SCRIPTS), 'title': '测试', 'model': 'example/chat', 'thinking': 'high',
                   'images': [], 'allowModelChange': False, 'allowThinkingChange': False,
                   'revision': REVISION, 'inspectOnly': False, 'session': '', 'previous': ''}
        with patch.object(flow, 'OpenCode', return_value=self.driver), patch.object(flow, 'current_session', return_value='ses_a'):
            for key in ['first', 'second', 'after_takeover']:
                with db:
                    db.execute("""INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase)
                                  VALUES (?,?,'task-1',?,'','reserved')""", (key, run, request['session']))
                if key == 'after_takeover':
                    self.markers.insert(0, {'id': 'idle_external', 'time': {'created': 25}})
                action = 'resume-turn' if request['session'] else 'start-turn'
                request.update(id=key, prompt=key)
                flow.supervise(db, action, request)
                flow.supervise(db, action, request)
                row = flow.turn(db, key)
                if key == 'after_takeover':
                    self.assertEqual(row['phase'], 'unsent')
                    self.assertIn('结束标记已变化', row['reason'])
                    break
                self.assertEqual((row['phase'], row['report'], row['detail']), ('succeeded', 'completed', '交付'), row['reason'])
                request.update(session=row['session_id'], previous=row['message_id'])
                self.assertEqual(flow.resume_boundary(db, key, request), 'idle_' + key)
        self.assertEqual(self.posts, [('POST', 'session')])
        self.assertEqual(prompts, ['first', 'second'])

    def test_late_prompt_rejection_respects_delivery_feedback_and_control(self):
        self.markers.clear()
        for evidence, expected in [('none', 'unsent'), ('delivery', 'unknown'), ('progress', 'unknown'),
                                   ('report', 'unknown'), ('recall', 'unknown'), ('new_control', 'unknown'),
                                   ('ended', 'succeeded')]:
            with self.subTest(evidence=evidence):
                db, run = self.isolated_db()
                with db:
                    db.execute("""INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase)
                                  VALUES (?,?,'task-1','ses_a','','reserved')""", (TURN, run))
                request = {'id': TURN, 'revision': REVISION, 'inspectOnly': False, 'session': 'ses_a', 'previous': ''}

                def reject(payload):
                    self.assertEqual(payload['id'], 'msg_target')
                    if evidence == 'delivery':
                        flow.supervise(db, 'observe', dict(request, inspectOnly=True))
                    elif evidence == 'recall':
                        with db:
                            db.execute("UPDATE flow_turns SET intent='pause' WHERE id=?", (TURN,))
                            db.execute('UPDATE flow_turn_boundaries SET recall_requested=1 WHERE turn_id=?', (TURN,))
                    elif evidence == 'ended':
                        flow.settle(db, TURN, 'succeeded', '', 'msg_end')
                    elif evidence == 'new_control':
                        with db:
                            db.execute("UPDATE flow_turns SET phase='unknown',intent='stop',reason='新控制' WHERE id=?", (TURN,))
                            db.execute('INSERT INTO flow_control_attempts(turn_id,revision) VALUES (?,?)', (TURN, REVISION + 1))
                    elif evidence in ('progress', 'report'):
                        with db:
                            db.execute('UPDATE flow_turns SET progress=?,report=? WHERE id=?',
                                       ('进展' if evidence == 'progress' else '', 'completed' if evidence == 'report' else '', TURN))
                    raise flow.PromptRejected('输入被拒绝')

                with patch.object(flow, 'OpenCode', return_value=self.driver), \
                        patch.object(self.driver, 'prepare', return_value={'id': 'msg_target'}), \
                        patch.object(self.driver, 'send', side_effect=reject) as send:
                    flow.supervise(db, 'resume-turn', request)
                    send.assert_called_once()
                row = flow.turn(db, TURN)
                self.assertEqual(row['phase'], expected, row['reason'])
                if evidence == 'new_control':
                    self.assertEqual(row['reason'], '新控制')
                elif expected == 'unknown':
                    self.assertIn('核对', row['reason'])
                self.assertEqual(self.posts, [])

    def test_check_during_send_only_records_confirmed_end(self):
        db, run = self.isolated_db()
        with db:
            db.execute("""INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase,intent)
                          VALUES (?,?,'task-1','ses_a','msg_target','sending','pause')""", (TURN, run))
            db.execute('INSERT INTO flow_turn_boundaries(turn_id,previous_idle) VALUES (?,?)', (TURN, 'msg_before'))
        request = {'id': TURN, 'revision': REVISION, 'inspectOnly': True, 'previous': 'msg_previous'}
        with patch.object(flow, 'OpenCode', return_value=self.driver), patch.object(flow.time, 'sleep') as wait:
            self.queue = [{'id': 'msg_target'}]
            flow.supervise(db, 'observe', request)
            self.queue.clear()
            flow.supervise(db, 'observe', request)
            row = flow.turn(db, TURN)
            self.assertEqual((row['phase'], row['dirty']), ('sending', 0))
            self.markers.insert(0, self.end)
            self.active = False
            flow.supervise(db, 'observe', request)
            self.assertEqual(flow.turn(db, TURN)['phase'], 'interrupted')
            self.assertEqual(self.posts, [])
            wait.assert_not_called()

    def test_single_check_cannot_take_over_continuous_supervision(self):
        db, run = self.isolated_db()
        with db:
            db.execute("""INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase)
                          VALUES (?,?,'task-1','ses_a','msg_target','unknown')""", (TURN, run))
            db.execute('INSERT INTO flow_turn_boundaries(turn_id,previous_idle) VALUES (?,?)', (TURN, 'msg_before'))
        request = {'id': TURN, 'revision': REVISION, 'inspectOnly': True, 'previous': 'msg_previous'}
        with patch.object(flow, 'OpenCode', return_value=self.driver):
            # 请求发出时仍在运行，执行核对前原监督者已失联。单次核对只能确认终态。
            flow.supervise(db, 'observe', request)
            row = flow.turn(db, TURN)
            self.assertEqual((row['phase'], row['dirty']), ('unknown', 0))
            self.assertEqual(self.posts, [])

            def finish(path, method='GET', data=None, **kwargs):
                if path == 'experimental/session/ses_a/wait' and method == 'POST':
                    self.assertEqual(flow.turn(db, TURN)['phase'], 'running')
                    self.posts.append((method, path))
                    self.markers.insert(0, self.end)
                    self.active = False
                    return None
                return self.respond(path, method, data, **kwargs)

            self.driver.call.side_effect = finish
            flow.supervise(db, 'observe', dict(request, inspectOnly=False))
            self.assertEqual(flow.turn(db, TURN)['phase'], 'interrupted')
            self.assertEqual(self.posts, [('POST', 'experimental/session/ses_a/wait')])

    def test_stale_control_and_read_only_check(self):
        request = {'id': TURN, 'revision': REVISION, 'inspectOnly': False, 'previous': ''}
        with closing(flow.open_db()) as db, patch.object(flow, 'OpenCode', return_value=self.driver):
            flow.supervise(db, 'interrupt', dict(request, revision=REVISION-1))
            self.assertEqual(flow.turn(db, TURN)['phase'], 'running')
            flow.supervise(db, 'observe', request)
            self.assertEqual(flow.turn(db, TURN)['phase'], 'unknown')
            self.assertEqual(self.posts, [])
            flow.supervise(db, 'interrupt', request)
            flow.supervise(db, 'interrupt', request)
            self.assertEqual(self.posts, [('POST', 'session/ses_a/interrupt')])
            self.assertEqual(flow.turn(db, TURN)['phase'], 'interrupted')
            previous = {'session': 'ses_a', 'previous': 'msg_target'}
            self.assertEqual(flow.resume_boundary(db, TURN, previous), 'msg_end')
            with self.assertRaises(Uncertain):
                flow.resume_boundary(db, TURN, dict(previous, session='ses_other'))

    def test_historical_end_does_not_interrupt_takeover(self):
        self.latest_user = {'id': 'msg_human'}
        self.markers = [{'id': 'msg_other', 'time': {'created': 50}}, self.end, self.before]
        self.assertEqual(self.driver.first_idle('msg_target', 'msg_before'), self.end)
        self.driver.interrupt('msg_target', 'msg_before', lambda: True)
        phase, _, end_idle = self.driver.observe('msg_target', 'msg_before', True, None)
        self.assertEqual(phase, 'superseded')
        self.assertEqual(end_idle, 'msg_end')
        self.assertEqual(self.posts, [])
        self.markers = [self.before]
        with self.assertRaises(Uncertain):
            self.driver.interrupt('msg_target', 'msg_before', lambda: True)
        self.assertEqual(self.posts, [])

    def test_same_millisecond_requires_native_order_and_boundary(self):
        self.end['time']['created'] = 20
        self.markers.insert(0, self.end)
        self.assertEqual(self.driver.first_idle('msg_target', 'msg_before'), self.end)
        with self.assertRaises(Uncertain):
            self.driver.first_idle('msg_target', 'msg_missing')
        self.end['time']['created'] = 19
        with self.assertRaises(Uncertain):
            self.driver.first_idle('msg_target', 'msg_before')

    def test_only_message_specific_404_can_trigger_recall_reconciliation(self):
        client = OpenCode.__new__(OpenCode)
        client.host, client.port, client.headers = 'localhost', 1, {}
        client.bind('ses_a')
        missing = {'_tag': 'MessageNotFoundError', 'sessionID': 'ses_a', 'messageID': 'msg_target'}
        with patch('http.client.HTTPConnection') as connection:
            response = connection.return_value.getresponse.return_value
            response.status = 404
            for body in [missing, dict(missing, _tag='SessionNotFoundError'), dict(missing, sessionID='ses_b'),
                         dict(missing, messageID='msg_other'), {}, None]:
                with self.subTest(body=body):
                    response.read.return_value = json.dumps(body).encode() if body else b''
                    with self.assertRaises(Uncertain) as raised:
                        client.target_user('msg_target')
                    self.assertEqual(isinstance(raised.exception, MessageNotFound), body == missing)

    def test_late_recall_cannot_override_observed_delivery_or_feedback(self):
        db, run = self.isolated_db()
        with db:
            db.execute("""INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase,intent)
                          VALUES (?,?,'task-1','ses_a','msg_target','unknown','pause')""", (TURN, run))
            db.execute('INSERT INTO flow_turn_boundaries(turn_id,previous_idle) VALUES (?,?)', (TURN, 'msg_before'))
        for evidence in ['delivery', 'progress', 'report']:
            with self.subTest(evidence=evidence):
                with db:
                    db.execute("UPDATE flow_turns SET progress='',report='' WHERE id=?", (TURN,))
                    db.execute('UPDATE flow_turn_boundaries SET recall_requested=1,delivery_confirmed=0 WHERE turn_id=?', (TURN,))

                def race(message, previous, _idle):
                    if evidence == 'delivery':
                        intent = flow.confirm_delivery(db, self.driver, TURN, message, previous, False, REVISION)
                        self.assertEqual(intent, 'pause')
                    else:
                        with db:
                            db.execute('UPDATE flow_turns SET progress=?,report=? WHERE id=?',
                                       ('进展' if evidence == 'progress' else '', 'completed' if evidence == 'report' else '', TURN))
                    return 'cancelled'

                with patch.object(self.driver, 'cancellation_status', side_effect=race):
                    flow.reconcile_recall(db, self.driver, TURN, 'msg_target', 'msg_previous', REVISION, 0)
                self.assertEqual(flow.turn(db, TURN)['phase'], 'unknown')
                # 迟到的排队查询也不能重新取得撤回权。
                flow.recall_pending(db, self.driver, TURN, 'msg_target', REVISION)
                self.assertEqual(self.posts, [])

    def test_lost_recall_response_is_reconciled_without_repeating_delete(self):
        db, run = self.isolated_db()
        with db:
            db.execute("""INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase,intent)
                          VALUES (?,?,'task-1','ses_a','msg_target','unknown','stop')""", (TURN, run))
            db.execute('INSERT INTO flow_turn_boundaries(turn_id,previous_idle) VALUES (?,?)', (TURN, 'msg_before'))
            db.execute('INSERT INTO flow_control_attempts(turn_id,revision) VALUES (?,?)', (TURN, REVISION))
        request = {'id': TURN, 'revision': REVISION, 'inspectOnly': False, 'previous': 'msg_previous'}
        self.active = False
        self.latest_user = {'id': 'msg_previous'}

        def respond(path, method='GET', data=None, **kwargs):
            if method == 'DELETE' and path == 'session/ses_a/inbox/msg_target':
                self.posts.append((method, path))
                self.queue.clear()
                raise TimeoutError()
            if path == 'session/ses_a/message/msg_target':
                raise MessageNotFound()
            return self.respond(path, method, data, **kwargs)

        self.driver.call.side_effect = respond
        with patch.object(flow, 'OpenCode', return_value=self.driver):
            # 目标消息 404、队列空、会话空闲仍不能证明撤回。
            flow.supervise(db, 'observe', request)
            self.assertEqual(flow.turn(db, TURN)['phase'], 'unknown')
            self.queue = [{'id': 'msg_target'}]
            flow.supervise(db, 'interrupt', dict(request, revision=REVISION - 1))
            self.assertEqual(self.posts, [])
            flow.supervise(db, 'interrupt', request)
            self.assertEqual(flow.turn(db, TURN)['phase'], 'unknown')
            with db:
                db.execute('UPDATE flow_control_attempts SET revision=? WHERE turn_id=?', (REVISION + 1, TURN))
            flow.supervise(db, 'observe', request)
            self.assertEqual(flow.turn(db, TURN)['phase'], 'unknown')
            flow.supervise(db, 'observe', dict(request, revision=REVISION + 1))
            self.assertEqual(flow.turn(db, TURN)['phase'], 'unsent')
            self.assertEqual(self.posts, [('DELETE', 'session/ses_a/inbox/msg_target')])

    def test_queue_disappearance_does_not_prove_cancellation(self):
        self.latest_user = {'id': 'msg_previous'}

        def status():
            return self.driver.cancellation_status('msg_target', 'msg_previous', 'msg_before')

        self.assertEqual(status(), 'waiting')
        self.active = False
        self.markers.insert(0, self.end)
        with self.assertRaisesRegex(Uncertain, '结束标记已变化'):
            status()
        self.markers.pop(0)
        self.assertEqual(status(), 'cancelled')
        self.latest_user = self.user
        self.assertEqual(status(), 'delivered')
        self.latest_user = {'id': 'msg_human'}
        with self.assertRaises(Uncertain):
            status()

    def test_resume_refuses_staged_revert_or_archive(self):
        self.active = False
        request = {'previous': 'msg_target', 'workspace': str(SCRIPTS)}
        for change, reason in [({'revert': {}}, '回退'), ({'time': {'archived': 42}}, '归档')]:
            with self.subTest(reason=reason):
                self.driver.call.side_effect = lambda path: ({'data': change} if path == 'session/ses_a'
                                                             else self.respond(path))
                with self.assertRaisesRegex(Uncertain, reason):
                    self.driver.verify_idle(request, 'msg_before')
        self.assertEqual(self.posts, [])

    def test_default_variant_and_thinking_permission_never_switch_provider(self):
        self.active = False
        http = self.respond
        model = {'providerID': 'example', 'id': 'chat'}

        def respond(path, *args):
            if path.startswith('skill?'):
                return {'data': [{'id': 'agent-orchestration', 'name': 'agent-orchestration', 'path': str(SCRIPTS.parent / 'SKILL.md')}]}
            if path.startswith('model?'):
                return {'data': [dict(model, enabled=True, variants=[], capabilities={'tools': True})]}
            if path == 'session/ses_a':
                return {'data': {'location': {'directory': str(SCRIPTS)}, 'model': model}}
            return http(path, *args)

        self.driver.call.side_effect = respond
        request = {'workspace': str(SCRIPTS), 'model': 'example/chat', 'thinking': 'default', 'images': [],
                   'session': 'ses_a', 'previous': 'msg_target', 'id': TURN, 'prompt': '继续',
                   'allowModelChange': False, 'allowThinkingChange': True}
        self.assertEqual(self.driver.prepare(request, 'msg_before', Mock())['text'], '继续')
        with self.assertRaisesRegex(Uncertain, '结束标记已变化'):
            self.driver.prepare(request, 'msg_older', Mock())
        model['providerID'] = 'different'
        request['model'] = 'different/chat'
        self.driver.call.side_effect = lambda path, *args: ({'data': {'location': {'directory': str(SCRIPTS)},
                                                           'model': {'providerID': 'example', 'id': 'chat'}}}
                                                      if path == 'session/ses_a' else respond(path, *args))
        with self.assertRaises(Uncertain):
            self.driver.prepare(request, 'msg_before', Mock())
        self.assertEqual(self.posts, [])


if __name__ == '__main__':
    _, database, TURN, revision, *args = sys.argv
    flow.RUNTIME = Path(database)
    REVISION = int(revision)
    if args == ['probe-lock']:
        with closing(flow.open_db()) as db, flow.preparation_lock(db, TURN) as acquired:
            print('acquired' if acquired else 'busy')
    else:
        unittest.main(argv=[sys.argv[0]])
