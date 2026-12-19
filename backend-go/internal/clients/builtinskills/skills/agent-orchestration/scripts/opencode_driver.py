"""OpenCode 2.x 本机轮次适配。只查询末次输入与结束标记，不记录聊天内容。"""
import base64
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
from urllib.parse import quote, urlencode, urlsplit


class Uncertain(Exception):
    pass


class MessageNotFound(Uncertain):
    """未查到指定输入，不单独作为撤回成功的依据。"""


class PromptRejected(Uncertain):
    """本机服务在入队前明确拒绝本次输入。"""


def current_session():
    session = os.getenv('OPENCODE_SESSION_ID', '')
    if not re.fullmatch(r'ses_[a-zA-Z0-9_-]+', session):
        raise Uncertain('请在受支持的 OpenCode 会话中执行')
    return session


def matches_model(current, expected):
    # 原生 switchModel 将缺省变体与 default 视为相同，不为两者互转发送切模请求。
    return bool(current and current['providerID'] == expected['providerID'] and current['id'] == expected['id'] and
                current.get('variant', 'default') == expected.get('variant', 'default'))


MAX_IMAGE_BYTES = 10 * 1024 * 1024


def image_uri(value):
    path = Path(value)
    if not path.is_file() or path.is_symlink() or path.stat().st_size > MAX_IMAGE_BYTES:
        raise Uncertain('任务图片已不可用')
    if hashlib.sha256(path.read_bytes()).hexdigest() != path.stem:
        raise Uncertain('任务图片已发生变化，请重新添加')
    return path.as_uri()


class OpenCode:
    def __init__(self, ensure=False):
        if ensure:
            binary = shutil.which('opencode')
            if not binary:
                raise Uncertain('未找到 OpenCode')
            # 由原生 CLI 按需连接/启动共享服务，命令行不携带用户输入。
            result = subprocess.run([binary, 'api', 'get', '/api/info'], timeout=45,
                                    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                    stderr=subprocess.DEVNULL, creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0))
            if result.returncode:
                raise Uncertain('无法连接 OpenCode 2.x 后台服务')
        root = Path(os.getenv('XDG_STATE_HOME') or Path.home() / '.local' / 'state')
        info = json.loads((root / 'opencode' / 'service.json').read_text('utf-8'))
        url = urlsplit(info['url'])
        if url.scheme != 'http' or url.hostname not in ('localhost', '127.0.0.1', '::1') or not url.port:
            raise Uncertain('仅支持本机 OpenCode 服务')
        self.host, self.port = url.hostname, url.port
        self.headers = {'Content-Type': 'application/json', 'X-OpenCode-Capabilities': 'experimental-media-uri'}
        if 'password' in info:
            token = base64.b64encode(('opencode:' + info['password']).encode()).decode()
            self.headers['Authorization'] = 'Basic ' + token
        server = self.call('info')
        if (server['pid'] != info['pid'] or not server['version'].startswith('2.') or
                info.get('version', server['version']) != server['version']):
            raise Uncertain('OpenCode 服务注册信息或版本已变化，请重新核对')

    def call(self, path, method='GET', data=None, timeout=20):
        connection = http.client.HTTPConnection(self.host, self.port, timeout=timeout)
        try:
            body = None if data is None else json.dumps(data, ensure_ascii=False).encode()
            connection.request(method, '/api/' + path, body, self.headers)
            response = connection.getresponse()
            if method == 'GET' and '/message/' in path and response.status == 404:
                # 会话不存在也是 404，只有明确指出目标输入缺失时才能继续核对撤回结果。
                try:
                    error = json.loads(response.read())
                except ValueError as exc:
                    raise Uncertain('无法识别 OpenCode 消息查询结果，请核对原生会话') from exc
                if (isinstance(error, dict) and error.get('_tag') == 'MessageNotFoundError' and
                        error.get('sessionID') == self.session and error.get('messageID') == path.rsplit('/', 1)[1]):
                    raise MessageNotFound('未查到本轮输入，请核对原生会话和排队情况')
            if method == 'POST' and path.endswith('/prompt') and response.status == 400:
                raise PromptRejected('OpenCode 拒绝了输入，请核对 Skill、图片和客户端版本')
            if not 200 <= response.status < 300:
                raise Uncertain(f'OpenCode 请求失败（HTTP {response.status}），请核对会话与版本')
            if path.startswith('experimental/media/'):
                return response.read(MAX_IMAGE_BYTES + 1)
            raw = response.read()
            return json.loads(raw) if raw else None
        finally:
            connection.close()

    def bind(self, session):
        if not re.fullmatch(r'ses_[a-zA-Z0-9_-]+', session):
            raise Uncertain('原生会话标识无效')
        self.session = session
        self.path = 'session/' + session

    def latest(self, kind):
        items = self.call(self.path + '/message?order=desc&limit=1&type=' + kind)['data']
        return items[0] if items else None

    def active(self):
        return self.session in self.call('session/active')['data']

    def pending(self):
        return self.call(self.path + '/inbox')['data']

    def verify_idle(self, request, previous_idle):
        if self.active() or self.pending():
            raise Uncertain('会话已有其他执行或排队输入，请在原生客户端核对')
        last = self.latest('user')
        if (last['id'] if last else '') != request['previous']:
            raise Uncertain('原生会话已被其他输入接管，不再派发')
        marker = self.latest('idle')
        if (marker['id'] if marker else '') != previous_idle:
            raise Uncertain('原生会话的结束标记已变化，请核对后续执行')
        if self.blocked():
            raise Uncertain('请先处理原生客户端的授权或问题')
        info = self.call(self.path)['data']
        # 原生 prompt 会提交暂存的回退，不能代替用户确认此操作。
        if info.get('revert') is not None:
            raise Uncertain('请先在原生客户端处理待确认的回退')
        if info.get('time', {}).get('archived') is not None:
            raise Uncertain('原生会话已归档，请先在原生客户端核对')
        if Path(info['location']['directory']).resolve() != Path(request['workspace']).resolve():
            raise Uncertain('原生会话的工作区已变更')
        return info.get('model')

    def loaded_skill(self, location, scripts):
        skills = self.call('skill' + location)['data']
        skill = next((s for s in skills if s['id'] == 'agent-orchestration'), None)
        packages = {Path(script).resolve().parents[1] for script in scripts}
        if skill and skill.get('path'):
            path = Path(skill['path']).resolve()
            if path in packages or (path.name == 'SKILL.md' and path.parent in packages):
                return skill
        raise Uncertain('当前工作区未加载已启用的编排 Skill，请检查副本与客户端配置')

    def prepare(self, request, previous_idle, require_start):
        workspace = request['workspace']
        location = '?' + urlencode({'location[directory]': workspace})
        skill = self.loaded_skill(location, request.get('skillScripts', [__file__]))
        provider, _, name = request['model'].partition('/')
        model = {'providerID': provider, 'id': name}
        if request['thinking'] and request['thinking'] != 'default':
            model['variant'] = request['thinking']
        models = self.call('model' + location)['data']
        selected = next((m for m in models if m['id'] == name and m['providerID'] == provider), None)
        if not selected or not selected['enabled']:
            raise Uncertain('指定模型不可用，请核对客户端中的 provider/model')
        if model.get('variant') and not any(v['id'] == model['variant'] for v in selected['variants']):
            raise Uncertain('该模型不支持指定的思考等级，请核对客户端中的模型变体')
        if not selected['capabilities']['tools']:
            raise Uncertain('该模型无法调用编排 Skill，请手动选择支持工具的模型')
        if request['images'] and 'image' not in selected['capabilities']['input']:
            raise Uncertain('当前模型不支持图片，请手动选择其他模型')
        files = [{'uri': image_uri(value)} for value in request['images'] or []]
        if not request['session']:
            require_start()
            created = self.call('session', 'POST', {'title': request['title'], 'model': model,
                                'location': {'directory': workspace}})['data']
            self.bind(created['id'])
            require_start(self.session)
        else:
            self.bind(request['session'])
        actual = self.verify_idle(request, previous_idle)
        if request['session'] and not matches_model(actual, model):
            same_model = actual and all(actual.get(k) == model[k] for k in ('providerID', 'id'))
            if not request['allowModelChange'] and not (same_model and request['allowThinkingChange']):
                raise Uncertain('原会话模型或思考等级已改变，请核对后手动选择模型')
            require_start()
            self.call(self.path + '/model', 'POST', {'model': model})
            actual = self.verify_idle(request, previous_idle)
        if not matches_model(actual, model):
            raise Uncertain('无法确认原生会话已采用指定模型和思考等级')
        return {'id': 'msg_apxf_' + request['id'], 'text': request['prompt'], 'delivery': 'queue',
                'skills': [{'id': skill['id']}], 'files': files}

    def send(self, payload):
        response = self.call(self.path + '/prompt', 'POST', payload)
        if response['data']['id'] != payload['id']:
            raise Uncertain('原生客户端未确认本轮消息标识')

    def verify_user(self, message):
        current = self.latest('user')
        if not current or current['id'] != message:
            raise Uncertain('未找到本轮消息或会话已被其他输入接管')
        return current

    def target_user(self, message):
        # 核对旧轮次时按 ID 定位，不能把接管后的新输入当成当前任务。
        item = self.call(self.path + '/message/' + quote(message, safe=''))['data']
        if item['id'] != message or item['type'] != 'user':
            raise Uncertain('未找到此轮次对应的原生输入')
        return item

    def queued(self, message):
        return any(item['id'] == message for item in self.pending())

    def cancel_pending(self, message):
        self.call(self.path + '/inbox/' + quote(message, safe=''), 'DELETE')

    def cancellation_status(self, message, previous, previous_idle):
        # DELETE 对已投递消息也是无操作。执行器可能还在退出，必须核对队列、旧输入和结束边界。
        pending = self.pending()
        active = self.active()
        last = self.latest('user')
        current = last['id'] if last else ''
        if current == message:
            return 'delivered'
        if current != previous or any(item['id'] != message for item in pending):
            raise Uncertain('原生会话已有其他输入，请核对撤回结果')
        if active or pending:
            return 'waiting'
        marker = self.latest('idle')
        if (marker['id'] if marker else '') != previous_idle:
            raise Uncertain('原生会话的结束标记已变化，请核对撤回结果')
        return 'cancelled'

    def interrupt(self, message, previous_idle, authorized):
        if not self.active() or self.first_idle(message, previous_idle):
            return
        if self.pending():
            raise Uncertain('会话含其他排队输入，未中断')
        # interrupt 作用于整个会话。核对用户输入后再查一次边界，避免期间已开始另一轮执行。
        self.verify_user(message)
        latest = self.latest('idle')
        if (latest['id'] if latest else '') != previous_idle:
            return
        if not authorized():
            raise Uncertain('此中断请求已失效')
        result = self.call(self.path + '/interrupt', 'POST')
        if not result['interrupted'] and not self.first_idle(message, previous_idle):
            raise Uncertain('原生客户端未确认中断，请核对轮次')

    def blocked(self):
        return bool(self.call(self.path + '/permission')['data'] or self.call(self.path + '/form')['data'])

    def ordered(self, earlier, later):
        # 同毫秒无法靠时间或客户端自选的消息 ID 排序。仅在此时核对最近一小段的原生顺序。
        ids = [item['id'] for item in self.call(self.path + '/message?order=desc&limit=8')['data']]
        return earlier in ids and later in ids and ids.index(earlier) > ids.index(later)

    def first_idle(self, message, previous_idle):
        # 上一轮结束标记由 ID 精确排除。
        created = self.target_user(message)['time']['created']
        query = {'order': 'desc'}
        first = None
        while True:
            page = self.call(self.path + '/message?' + urlencode(dict(query, type='idle', limit=8)))
            for marker in page['data']:
                if marker['id'] == previous_idle:
                    return first
                ended = marker['time']['created']
                if ended < created or (ended == created and not self.ordered(message, marker['id'])):
                    raise Uncertain('无法确认原生输入与结束标记的先后顺序，请核对轮次')
                first = marker
            cursor = page['cursor'].get('next')
            if not cursor:
                if previous_idle:
                    raise Uncertain('原生会话的历史边界已变化，请核对轮次')
                return first
            query = {'cursor': cursor}

    def observe(self, message, previous_idle, inspect_only, on_running):
        marker = self.first_idle(message, previous_idle)
        last_reason = None
        if not marker:
            self.verify_user(message)
        while not marker:
            if not self.active():
                # 结束可能恰好发生于两次读取之间。空闲本身不代表已结束。
                marker = self.first_idle(message, previous_idle)
                break
            reason = '等待原生客户端授权或回答' if self.blocked() else ''
            if inspect_only:
                return 'running', reason, ''
            if reason != last_reason:
                on_running(reason)
                last_reason = reason
            try:
                self.call('experimental/' + self.path + '/wait', 'POST', timeout=30)
            except TimeoutError:
                # 只续订等待，顺便核对原生授权；超时不能推断中断，更不能重发输入。
                idle = self.latest('idle')
                if (idle['id'] if idle else '') != previous_idle:
                    marker = self.first_idle(message, previous_idle)
                else:
                    self.verify_user(message)
                continue
            marker = self.first_idle(message, previous_idle)
            break
        if not marker:
            raise Uncertain('未确认本轮对话结束，请在原生客户端核对')
        current = self.latest('user')
        last_idle = self.latest('idle')
        if (not current or current['id'] != message or not last_idle or last_idle['id'] != marker['id'] or
                self.pending() or self.blocked()):
            return 'superseded', '原生会话已有其他执行或待处理事项，不自动继续', marker['id']
        outcome = marker['outcome']
        reasons = {'succeeded': '', 'interrupted': '原生对话已中断', 'failed': '原生对话执行失败'}
        if outcome not in reasons:
            raise Uncertain('无法识别原生对话结果')
        return outcome, reasons[outcome], marker['id']

    def read_image(self, file):
        if file['mime'] not in ('image/png', 'image/jpeg'):
            raise Uncertain('任务预览仅支持 PNG 或 JPEG')
        if 'data' in file:
            encoded = file['data']
            if not isinstance(encoded, str) or len(encoded) > (MAX_IMAGE_BYTES + 2) // 3 * 4:
                raise Uncertain('原生图片编码无效或过大')
            data = base64.b64decode(encoded, validate=True)
        else:
            # 只向已验证的本机服务取媒体，不访问 source.uri、任意链接或本机文件。
            ref = file.get('uri')
            if not isinstance(ref, str) or not re.fullmatch(r'media:[0-9a-f]{64}', ref):
                raise Uncertain('原生图片引用无效')
            digest = ref[6:]
            data = self.call('experimental/media/' + digest, timeout=3)
            if hashlib.sha256(data).hexdigest() != digest:
                raise Uncertain('原生图片校验失败')
        if not data or len(data) > MAX_IMAGE_BYTES:
            raise Uncertain('原生图片为空或超过 10 MiB')
        return data

    def join(self):
        self.bind(current_session())
        user = self.latest('user')
        info = self.call(self.path)['data']
        model = info.get('model')
        idle = self.latest('idle')
        if not user or not self.active() or not model:
            raise Uncertain('无法确认当前轮次或模型，请检查原生会话')
        if idle:
            ended, created = idle['time']['created'], user['time']['created']
            if ended > created or (ended == created and not self.ordered(idle['id'], user['id'])):
                raise Uncertain('无法确认当前输入是否属于活跃轮次')
        # 只在首次接入时使用目标输入原文；派发消息即使丢失本机记录也不能转为新任务。
        prompt = user.get('text')
        if not isinstance(prompt, str) or not prompt.strip() or not user.get('id'):
            raise Uncertain('未取得当前用户输入或消息标识，不能登记原生任务')
        mentioned = any(s.get('id') == 'agent-orchestration' and s.get('mention') for s in user.get('skills', []))
        explicit = re.search(r'(?<![A-Za-z0-9_-])@agent-orchestration(?![A-Za-z0-9_-])', prompt)
        if user['id'].startswith('msg_apxf_') or not (mentioned or explicit):
            raise Uncertain('未识别到主动接入请求，请在原生会话中使用 @agent-orchestration 指定任务')
        location = '?' + urlencode({'location[directory]': info['location']['directory']})
        self.loaded_skill(location, [__file__])
        return {'client': 'opencode', 'sessionId': self.session, 'messageId': user['id'], 'prompt': prompt,
                'previousIdle': idle['id'] if idle else '',
                'workspace': info['location']['directory'], 'model': model['providerID'] + '/' + model['id'],
                'thinkingLevel': model.get('variant', '')}, user.get('files', [])
