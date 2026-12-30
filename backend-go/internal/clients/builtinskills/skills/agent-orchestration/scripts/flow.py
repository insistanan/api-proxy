"""Submit one business request to the current user's local gateway."""
import argparse
import json
import os
from pathlib import Path
import re
import secrets
import socket
import stat
import struct
import sys
import tempfile
import time


ROOT = Path.home() / '.api-proxy' / 'agent-flow'
LIMIT = 512 * 1024
FEEDBACK = ('progress', 'decision', 'finish', 'fail')


class SubmissionError(RuntimeError):
    def __init__(self, status, message):
        super().__init__(message)
        self.status = status


class Unavailable(Exception):
    """The local endpoint was absent before a request could be sent."""


def encode(value):
    return json.dumps(value, ensure_ascii=False, allow_nan=False, separators=(',', ':')).encode('utf-8')


def unique_fields(items):
    result = {}
    for key, value in items:
        if key in result:
            raise ValueError('请求字段重复')
        result[key] = value
    return result


def binding():
    flow_client = os.environ.get('API_PROXY_FLOW_CLIENT', '').strip()
    flow_session = os.environ.get('API_PROXY_FLOW_SESSION_ID', '').strip()
    if flow_client and flow_session:
        if not re.fullmatch(r'[A-Za-z0-9_-]{1,64}', flow_client) or not re.fullmatch(r'[A-Za-z0-9_-]{1,512}', flow_session):
            raise ValueError('受管会话环境变量无效')
        return {'client': flow_client, 'sessionId': flow_session, 'workspace': os.getcwd()}
    codex_thread = os.environ.get('CODEX_THREAD_ID', '').strip()
    if flow_client == 'codex' and codex_thread:
        if not re.fullmatch(r'[A-Za-z0-9_-]{1,512}', codex_thread):
            raise ValueError('Codex 会话环境变量无效')
        return {'client': 'codex', 'sessionId': codex_thread, 'workspace': os.getcwd()}
    session = os.environ.get('OPENCODE_SESSION_ID', '')
    if re.fullmatch(r'ses[A-Za-z0-9_-]{1,509}', session):
        return {'client': 'opencode', 'sessionId': session, 'workspace': os.getcwd()}
    if codex_thread:
        if not re.fullmatch(r'[A-Za-z0-9_-]{1,512}', codex_thread):
            raise ValueError('Codex 会话环境变量无效')
        return {'client': 'codex', 'sessionId': codex_thread, 'workspace': os.getcwd()}
    raise ValueError('请在当前 OpenCode 或受管 Codex / Claude Code / Pi 会话中调用编排技能')


def read_exact(stream, size):
    data = bytearray()
    while len(data) < size:
        chunk = stream.read(size - len(data))
        if not chunk:
            raise EOFError('未收到完整回执')
        data.extend(chunk)
    return bytes(data)


def exchange(stream, data):
    frame = memoryview(struct.pack('>I', len(data)) + data)
    while frame:
        sent = stream.write(frame)
        if not sent:
            raise OSError('请求未完整写入')
        frame = frame[sent:]
    size, = struct.unpack('>I', read_exact(stream, 4))
    if not 0 < size <= LIMIT:
        raise ValueError('回执长度无效')
    return json.loads(read_exact(stream, size).decode('utf-8'), object_pairs_hook=unique_fields)


def unix_request(data):
    directory = ROOT / 'ipc'
    path = directory / 'gateway.sock'
    try:
        parent = directory.lstat()
        endpoint = path.lstat()
    except FileNotFoundError as exc:
        raise Unavailable from exc
    uid = os.geteuid()
    if (not stat.S_ISDIR(parent.st_mode) or parent.st_uid != uid or parent.st_mode & 0o077
            or not stat.S_ISSOCK(endpoint.st_mode) or endpoint.st_uid != uid):
        raise ValueError('本机编排通道权限无效')
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as client:
        client.settimeout(35)
        try:
            client.connect(str(path))
        except (FileNotFoundError, ConnectionRefusedError) as exc:
            raise Unavailable from exc
        if sys.platform == 'linux':
            _, peer, _ = struct.unpack('iII', client.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
        elif sys.platform == 'darwin':
            import ctypes
            peer_id, group_id = ctypes.c_uint(), ctypes.c_uint()
            if ctypes.CDLL(None).getpeereid(client.fileno(), ctypes.byref(peer_id), ctypes.byref(group_id)):
                raise ValueError('无法核对网关用户')
            peer = peer_id.value
        else:
            raise ValueError('当前系统不支持本机编排通信')
        if peer != uid:
            raise ValueError('网关与当前客户端的系统用户不一致')
        with client.makefile('rwb', buffering=0) as stream:
            return exchange(stream, data)


def windows_request(data):
    import ctypes as c
    from ctypes import wintypes as w
    import msvcrt

    kernel = c.WinDLL('kernel32', use_last_error=True)
    security = c.WinDLL('advapi32', use_last_error=True)
    kernel.GetCurrentProcess.restype = w.HANDLE
    kernel.OpenProcess.argtypes = [w.DWORD, w.BOOL, w.DWORD]
    kernel.OpenProcess.restype = w.HANDLE
    kernel.CloseHandle.argtypes = [w.HANDLE]
    kernel.GetNamedPipeServerProcessId.argtypes = [w.HANDLE, c.POINTER(w.DWORD)]
    kernel.WaitNamedPipeW.argtypes = [w.LPCWSTR, w.DWORD]
    kernel.WaitNamedPipeW.restype = w.BOOL
    kernel.LocalFree.argtypes = [w.HLOCAL]
    security.OpenProcessToken.argtypes = [w.HANDLE, w.DWORD, c.POINTER(w.HANDLE)]
    security.GetTokenInformation.argtypes = [w.HANDLE, c.c_int, c.c_void_p, w.DWORD, c.POINTER(w.DWORD)]
    security.ConvertSidToStringSidW.argtypes = [c.c_void_p, c.POINTER(w.LPWSTR)]

    def user_sid(process):
        token = w.HANDLE()
        if not security.OpenProcessToken(process, 0x0008, c.byref(token)):
            raise c.WinError(c.get_last_error())
        try:
            length = w.DWORD()
            security.GetTokenInformation(token, 1, None, 0, c.byref(length))
            if not length.value:
                raise c.WinError(c.get_last_error())
            info = c.create_string_buffer(length.value)
            if not security.GetTokenInformation(token, 1, info, len(info), c.byref(length)):
                raise c.WinError(c.get_last_error())
            sid = w.LPWSTR()
            if not security.ConvertSidToStringSidW(c.c_void_p.from_buffer(info), c.byref(sid)):
                raise c.WinError(c.get_last_error())
            try:
                return sid.value
            finally:
                kernel.LocalFree(c.cast(sid, w.HLOCAL))
        finally:
            kernel.CloseHandle(token)

    owner = user_sid(kernel.GetCurrentProcess())
    path = r'\\.\pipe\api-proxy-agent-flow-' + owner
    deadline = time.monotonic() + 10.0
    while True:
        try:
            stream = open(path, 'r+b', buffering=0)
            break
        except FileNotFoundError as exc:
            raise Unavailable from exc
        except OSError as exc:
            if getattr(exc, 'winerror', None) != 231:
                raise
            remaining = int((deadline - time.monotonic()) * 1000)
            if remaining <= 0:
                raise
            if not kernel.WaitNamedPipeW(path, min(remaining, 1000)):
                if c.get_last_error() == 2:
                    raise Unavailable from exc
    with stream:
        pid = w.DWORD()
        if not kernel.GetNamedPipeServerProcessId(msvcrt.get_osfhandle(stream.fileno()), c.byref(pid)):
            raise c.WinError(c.get_last_error())
        process = kernel.OpenProcess(0x1000, False, pid.value)
        if not process:
            raise c.WinError(c.get_last_error())
        try:
            if user_sid(process) != owner:
                raise ValueError('网关与当前客户端的系统用户不一致')
        finally:
            kernel.CloseHandle(process)
        return exchange(stream, data)


def submit(source, request):
    if len(encode(request)) > LIMIT:
        raise ValueError('编排请求超过 512 KiB')
    data = encode({'binding': source, 'request': request})
    if len(data) > LIMIT + 16384:
        raise ValueError('编排请求超出通道限制')
    reply = windows_request(data) if os.name == 'nt' else unix_request(data)
    if not isinstance(reply, dict):
        raise ValueError('网关回执无效')
    if reply.get('error'):
        if reply.get('code') not in ('invalid', 'missing', 'conflict'):
            raise ValueError('网关未确认请求结果')
        raise RuntimeError(reply['error'])
    receipt = reply.get('receipt')
    if not isinstance(receipt, dict) or receipt.get('version') != 1 or not receipt.get('runId'):
        raise ValueError('网关未确认运行')
    body = request['body']
    if request['action'] == 'history':
        page = receipt.get('history')
        if (receipt.get('status') != 'history' or any(receipt.get(k) != body[k] for k in ('runId', 'turn'))
                or not isinstance(page, dict) or any(page.get(k) != body[k] for k in ('source', 'mode'))
                or not isinstance(page.get('items'), list) or type(page.get('done')) is not bool
                or page['done'] == ('cursor' in page)):
            raise ValueError('历史回执与请求不符')
        for item in page['items']:
            if (not isinstance(item, dict) or item.get('role') not in ('user', 'assistant')
                    or not isinstance(item.get('text'), str)):
                raise ValueError('历史条目无效')
        for pos in page['items'] + ([] if page['done'] else [page['cursor']]):
            if not isinstance(pos, dict) or any(type(pos.get(k)) is not int or pos[k] < 0 for k in ('position', 'offset')):
                raise ValueError('历史位置无效')
    elif request['action'] == 'context':
        if receipt.get('status') != 'context' or not isinstance(receipt.get('context'), dict):
            raise ValueError('编排上下文回执无效')
    elif request['action'] == 'append':
        if receipt.get('status') != 'appended' or receipt.get('requestId') != body['id'] or receipt.get('runId') != body['runId']:
            raise ValueError('追加任务回执与请求不符')
    elif request['action'] == 'connect':
        if receipt.get('status') != 'registered' or receipt.get('requestId') != body['id'] or not receipt.get('turn'):
            raise ValueError('登记回执与请求不符')
        plan = body.get('handoff', body.get('plan'))
        if receipt.get('registrationOnly', False) != (isinstance(plan, dict) and plan.get('registrationOnly', False)):
            raise ValueError('登记模式与请求不符')
    elif receipt.get('status') != 'accepted' or any(receipt.get(k) != body[k] for k in ('runId', 'turn', 'eventId')):
        raise ValueError('反馈回执与请求不符')
    return receipt


def stage(source, request):
    body = request['body']
    if request['action'] not in FEEDBACK or request['lookup']:
        raise ValueError('仅已登记轮次的反馈可以离线暂存')
    receipt = ROOT / 'receipts' / (body['turn'] + '.json')
    if receipt.is_symlink() or not receipt.is_file() or receipt.stat().st_size > 32768:
        raise ValueError('未找到本轮登记回执，不能离线暂存')
    registered = json.loads(receipt.read_text(encoding='utf-8'), object_pairs_hook=unique_fields)
    if (not isinstance(registered, dict) or registered.get('binding') != source
            or registered.get('runId') != body['runId'] or registered.get('turn') != body['turn']):
        raise ValueError('当前会话与登记回执不符，不能离线暂存')
    directory = ROOT / 'pending'
    if not directory.is_dir() or directory.is_symlink():
        raise ValueError('网关尚未建立离线反馈目录')
    if os.name != 'nt':
        info = directory.stat()
        if info.st_uid != os.geteuid() or info.st_mode & 0o077:
            raise ValueError('离线反馈目录权限无效')
    target = directory / (body['eventId'] + '.json')
    data = encode({'binding': source, 'request': request})
    with tempfile.NamedTemporaryFile(dir=directory, prefix='.writing-', delete=False) as temp:
        path = Path(temp.name)
        try:
            temp.write(data)
            temp.flush()
            os.fsync(temp.fileno())
        except BaseException:
            temp.close()
            path.unlink()
            raise
    try:
        try:
            os.link(path, target)
        except FileExistsError:
            if target.is_symlink() or target.read_bytes() != data:
                raise ValueError('反馈编号与已暂存内容冲突')
    finally:
        path.unlink()
    return {'status': 'pending', 'eventId': body['eventId'], 'message': '已暂存，网关未确认'}


def save_request(path, body):
    # 在发出请求之前持久化编号；写入失败时保留原文件，不提交请求。
    with tempfile.NamedTemporaryFile(dir=path.parent, prefix='.flow-', delete=False) as temp:
        staged = Path(temp.name)
        try:
            temp.write(encode(body))
            temp.flush()
            os.fsync(temp.fileno())
        except BaseException:
            temp.close()
            staged.unlink()
            raise
    try:
        os.replace(staged, path)
    finally:
        staged.unlink(missing_ok=True)


def main():
    parser = argparse.ArgumentParser(description='智能体编排')
    parser.add_argument('action', choices=('connect', 'handoff', 'history', 'context', 'append', *FEEDBACK))
    parser.add_argument('--lookup', action='store_true', help='只核对原请求回执')
    parser.add_argument('--input-file', type=Path, help='直接读取 UTF-8 JSON 请求文件，避免 shell 管道转码')
    parser.add_argument('--remove-input', action='store_true', help='收到确认后删除临时请求文件；未知结果和离线暂存时保留')
    args = parser.parse_args()
    if args.remove_input and args.input_file is None:
        raise ValueError('--remove-input 需要 --input-file')
    if args.input_file is not None:
        with args.input_file.open('rb') as stream:
            raw = stream.read(LIMIT + 1)
    else:
        raw = sys.stdin.buffer.read(LIMIT + 1)
    if len(raw) > LIMIT:
        raise ValueError('编排请求超过 512 KiB')
    body = json.loads(raw.decode('utf-8-sig'), object_pairs_hook=unique_fields)
    if not isinstance(body, dict):
        raise ValueError('请求必须是 UTF-8 JSON 对象')
    if args.action == 'handoff':
        if not isinstance(body.get('handoff'), dict) or 'plan' in body:
            raise ValueError('handoff 需要独立的接力提纲')
        args.action = 'connect'
    if args.action == 'history' and args.lookup:
        raise ValueError('history 不支持 --lookup')
    source = binding()
    key = 'id' if args.action in ('connect', 'append', 'context') else 'eventId'
    if args.action not in ('context', 'history'):
        if key not in body and not args.lookup:
            body[key] = secrets.token_hex(16)
            if args.remove_input or (args.input_file is not None and 'handoff' in body):
                save_request(args.input_file, body)
        if not re.fullmatch(r'[A-Za-z0-9_-]{16,64}', body.get(key, '')):
            raise ValueError('需要原请求编号')
    if args.action in FEEDBACK:
        for field in ('runId', 'turn'):
            if not re.fullmatch(r'[A-Za-z0-9_-]{1,128}', body.get(field, '')):
                raise ValueError('反馈需要已登记的运行编号和轮次')
    request = {'version': 1, 'action': args.action, 'lookup': args.lookup, 'body': body}
    try:
        result = submit(source, request)
    except Unavailable:
        if args.action not in FEEDBACK or args.lookup:
            raise SubmissionError('not_sent', '无法连接网关，本次请求未发出。请保留原文件，恢复连接后重试原命令。')
        try:
            result = stage(source, request)
        except OSError as exc:
            raise SubmissionError('not_sent', f'请求未发出，暂存失败，请保留原文件。{exc}') from exc
    except (EOFError, OSError, ValueError) as exc:
        if args.action in ('context', 'history'):
            raise RuntimeError(f'未能读取编排上下文。{exc}') from exc
        raise SubmissionError('unknown', f'结果未确认。保留 {key}={body[key]}，使用 --lookup 核对原请求。{exc}') from exc
    print(encode(result).decode('utf-8'))
    if args.remove_input and result['status'] != 'pending':
        try:
            args.input_file.unlink()
        except OSError as exc:
            raise SubmissionError('confirmed_cleanup_failed', f'操作已确认，但清理临时请求文件失败：{args.input_file}。{exc}') from exc
    return 2 if result['status'] == 'pending' else 0


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (OSError, ValueError, TypeError, RuntimeError) as exc:
        print(encode({'status': getattr(exc, 'status', 'error'), 'message': str(exc)}).decode('utf-8'), file=sys.stderr)
        sys.exit(1)
