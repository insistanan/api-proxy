"""本机协议用例。模拟网关传输，文件只写临时目录。"""
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import struct
import sys
import tempfile
import unittest
from unittest.mock import patch


SCRIPTS = Path(__file__).resolve().parents[3] / 'clients/builtinskills/skills/agent-orchestration/scripts'
spec = importlib.util.spec_from_file_location('flow', SCRIPTS / 'flow.py')
flow = importlib.util.module_from_spec(spec)
spec.loader.exec_module(flow)


class FragmentedChannel:
    """模拟短读和短写。"""

    def __init__(self, response):
        self.sent = bytearray()
        self.response = io.BytesIO(response)

    def read(self, size):
        return self.response.read(min(size, 3))

    def write(self, data):
        part = data[:4]
        self.sent.extend(part)
        return len(part)


class OpenCodeTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        for name in ('pending', 'receipts'):
            (self.root / name).mkdir(mode=0o700)
        stack = contextlib.ExitStack()
        self.addCleanup(stack.close)
        stack.enter_context(patch.object(flow, 'ROOT', self.root))
        stack.enter_context(patch.dict(os.environ, OPENCODE_SESSION_ID='ses_sample'))
        stack.enter_context(patch.object(flow.secrets, 'token_hex', return_value='abcd' * 8))
        self.endpoint = stack.enter_context(patch.object(flow, 'windows_request' if os.name == 'nt' else 'unix_request'))
        self.source = flow.binding()
        self.body = {'runId': 'skill-sample', 'turn': 'turn_sample', 'eventId': 'event_1234567890', 'text': '检查完成'}
        self.record = {'runId': self.body['runId'], 'turn': self.body['turn'], 'binding': self.source,
                       'messageId': 'msg_sample', 'scope': 'sample'}
        self.receipt = self.root / 'receipts' / 'turn_sample.json'
        self.pending = self.root / 'pending' / (self.body['eventId'] + '.json')

    def invoke(self, args, body):
        raw = body if isinstance(body, bytes) else flow.encode(body)
        output = io.StringIO()
        with patch.object(sys, 'argv', ['flow.py', *args]), \
                patch.object(sys, 'stdin', io.TextIOWrapper(io.BytesIO(raw), encoding='utf-8')), \
                contextlib.redirect_stdout(output):
            code = flow.main()
        return code, json.loads(output.getvalue())

    def test_handoff_lookup_and_stateless_history(self):
        path = self.root / 'handoff.json'
        path.write_bytes(flow.encode({'title': '接力', 'handoff': {'brief': '核实', 'registrationOnly': True}}))
        args = ['handoff', '--input-file', str(path)]
        self.endpoint.side_effect = EOFError
        with self.assertRaisesRegex(flow.SubmissionError, '--lookup'):
            self.invoke(args, b'')
        sent = json.loads(self.endpoint.call_args.args[0])['request']
        self.assertEqual(sent['action'], 'connect')
        self.assertEqual(sent['body'], json.loads(path.read_bytes()))
        reply = {'version': 1, 'status': 'registered', 'turn': 'sample', 'runId': 'run',
                 'requestId': sent['body']['id'], 'registrationOnly': True}
        self.endpoint.side_effect = None
        self.endpoint.return_value = {'receipt': reply}
        self.assertEqual(self.invoke([*args, '--lookup'], b''), (0, reply))
        body = {'runId': 'run', 'turn': 'sample', 'mode': 'users', 'source': 'start'}
        page = {'source': 'start', 'mode': 'users', 'items': [], 'done': True}
        history = {'version': 1, 'status': 'history', 'turn': 'sample', 'runId': 'run', 'history': page}
        self.endpoint.return_value = {'receipt': history}
        self.assertEqual(self.invoke(['history'], body), (0, history))
        self.assertEqual(json.loads(self.endpoint.call_args.args[0])['request']['body'], body)
        history['turn'] = 'old'
        with self.assertRaises(RuntimeError):
            self.invoke(['history'], body)
        self.endpoint.side_effect = flow.Unavailable
        with self.assertRaises(flow.SubmissionError):
            self.invoke(['history'], body)
        self.assertEqual(list((self.root / 'pending').iterdir()), [])

    def test_frame_short_reads_and_writes(self):
        reply = {'receipt': {'version': 1, 'status': 'registered'}}
        data = flow.encode(reply)
        wire = FragmentedChannel(struct.pack('>I', len(data)) + data)
        payload = flow.encode({'text': '本机请求'})
        self.assertEqual(flow.exchange(wire, payload), reply)
        self.assertEqual(wire.sent, struct.pack('>I', len(payload)) + payload)
        for response in (b'', struct.pack('>I', 2) + b'{', struct.pack('>I', flow.LIMIT + 1), bytes(4)):
            with self.subTest(response=response), self.assertRaises((ValueError, EOFError)):
                flow.exchange(FragmentedChannel(response), payload)

    def test_frame_accepts_large_context_within_protocol_limit(self):
        reply = {'receipt': {'context': {'tasks': [
            {'id': f'task-{i}', 'needs': ['dependency-' + 'x' * 56] * 6} for i in range(200)
        ]}}}
        raw = flow.encode(reply)
        self.assertGreater(len(raw), 65536)
        self.assertLess(len(raw), flow.LIMIT)
        wire = FragmentedChannel(struct.pack('>I', len(raw)) + raw)
        self.assertEqual(flow.exchange(wire, b'{}'), reply)

    def test_connect_and_read_only_lookup_keep_request(self):
        request_id = 'abcd' * 8
        reply = {'version': 1, 'requestId': request_id, 'runId': 'skill-' + request_id,
                 'turn': 'turn_sample', 'status': 'registered', 'missingImages': 1}
        self.endpoint.return_value = {'receipt': reply}
        for lookup in (False, True):
            args = ['connect', '--lookup'] if lookup else ['connect']
            body = {'title': '核对计划'}
            if lookup:
                body['id'] = request_id
            self.assertEqual(self.invoke(args, body), (0, reply))
            data = json.loads(self.endpoint.call_args.args[0])
            self.assertEqual(data['binding'], self.source)
            self.assertEqual(data['request'], {'version': 1, 'action': 'connect', 'lookup': lookup,
                                               'body': {'id': request_id, 'title': '核对计划'}})
        self.assertEqual(self.endpoint.call_count, 2)

    def test_input_file_preserves_unicode_for_connect_and_feedback(self):
        request_id = 'abcd' * 8
        plan = {'version': 1, 'sessions': ['review'], 'tasks': [
            {'id': 'prepare', 'session': 'origin', 'input': '确定只读范围，不写文档', 'needs': []},
            {'id': 'audit', 'session': 'review', 'model': 'local-m/deepseek',
             'input': '分析代码质量，列出 3—5 项问题，再交回原会话评分。🔎', 'needs': ['prepare']},
        ]}
        connect = {'id': request_id, 'title': '项目代码质量分析与评分', 'plan': plan}
        feedback = dict(self.body, text='交付：后端与管理台只读分析完成，不改代码。🔎')
        decision = {key: value for key, value in self.body.items() if key != 'text'}
        decision['decision'] = {'question': '选择评审范围？', 'options': [
            {'id': 'all', 'label': '完整项目', 'reason': '分析后交回原会话'},
        ]}
        path = self.root / '中文请求.json'
        for action, body in [('connect', connect), ('progress', feedback), ('decision', decision),
                             ('finish', feedback), ('fail', feedback)]:
            for bom in (b'', b'\xef\xbb\xbf'):
                with self.subTest(action=action, bom=bom):
                    path.write_bytes(bom + flow.encode(body))
                    if action == 'connect':
                        receipt = {'version': 1, 'status': 'registered', 'requestId': request_id,
                                   'runId': 'skill-' + request_id, 'turn': 'turn_sample'}
                    else:
                        receipt = {key: body[key] for key in ('runId', 'turn', 'eventId')}
                        receipt.update(version=1, status='accepted')
                    self.endpoint.return_value = {'receipt': receipt}
                    for lookup in (False, True):
                        args = [action, '--input-file', str(path)]
                        if lookup:
                            args.append('--lookup')
                        # 即使 stdin 已损坏，文件路径模式也不能读取或回退到 stdin。
                        self.assertEqual(self.invoke(args, b'???'), (0, receipt))
                        sent = json.loads(self.endpoint.call_args.args[0])
                        self.assertEqual(sent['request']['body'], body)
                        self.assertEqual(sent['request']['lookup'], lookup)
                    self.assertEqual(path.read_bytes(), bom + flow.encode(body))

    def test_remove_input_only_after_matching_registration_receipt(self):
        path = self.root / 'plan.json'
        path.write_bytes(flow.encode({'title': '登记接力', 'plan': {'registrationOnly': True}}))
        args = ['connect', '--input-file', str(path), '--remove-input']
        request_id = 'abcd' * 8
        receipt = {'version': 1, 'status': 'registered', 'requestId': request_id,
                   'runId': 'skill-' + request_id, 'turn': 'turn_sample'}
        self.endpoint.return_value = {'receipt': receipt}
        with self.assertRaisesRegex(flow.SubmissionError, '--lookup') as failure:
            self.invoke(args, b'')
        self.assertEqual(failure.exception.status, 'unknown')
        self.assertEqual(json.loads(path.read_bytes())['id'], request_id)
        receipt['registrationOnly'] = True
        with patch.object(Path, 'unlink', side_effect=PermissionError()), self.assertRaises(flow.SubmissionError) as failure:
            self.invoke([*args, '--lookup'], b'')
        self.assertEqual(failure.exception.status, 'confirmed_cleanup_failed')
        self.assertEqual(self.invoke([*args, '--lookup'], b''), (0, receipt))
        self.assertFalse(path.exists())

    def test_context_and_append_keep_run_revision_and_request_id(self):
        request_id = 'abcd' * 8
        context = {'version': 1, 'status': 'context', 'runId': 'run_sample',
                   'context': {'planRevision': 3, 'session': 'origin', 'tasks': []}}
        self.endpoint.return_value = {'receipt': context}
        self.assertEqual(self.invoke(['context'], {}), (0, context))
        sent = json.loads(self.endpoint.call_args.args[0])['request']
        self.assertEqual(sent['body'], {})
        body = {'runId': 'run_sample', 'planRevision': 3,
                'tasks': [{'id': 'extra', 'session': 'origin', 'input': '增加复核', 'needs': ['build']}],
                'dependencies': [{'task': 'accept', 'needs': ['extra']}]}
        reply = {'version': 1, 'status': 'appended', 'runId': 'run_sample', 'requestId': request_id}
        self.endpoint.return_value = {'receipt': reply}
        self.assertEqual(self.invoke(['append'], body), (0, reply))
        original = json.loads(self.endpoint.call_args.args[0])['request']['body']
        self.assertEqual(original, dict(body, id=request_id))
        self.assertEqual(self.invoke(['append', '--lookup'], original), (0, reply))
        self.assertEqual(json.loads(self.endpoint.call_args.args[0])['request']['body'], original)
        self.endpoint.return_value = {'receipt': dict(reply, runId='other_run')}
        with self.assertRaisesRegex(RuntimeError, 'id=' + request_id + '.*--lookup'):
            self.invoke(['append'], original)
        self.endpoint.side_effect = flow.Unavailable
        for action, request in [('context', {}), ('append', original)]:
            with self.subTest(action=action), self.assertRaises(RuntimeError):
                self.invoke([action], request)
        self.assertEqual(list((self.root / 'pending').iterdir()), [])

    def test_input_file_failure_never_submits_or_falls_back_to_stdin(self):
        path = self.root / 'request.json'
        with self.assertRaises(OSError):
            self.invoke(['connect', '--input-file', str(path)], {'title': '禁止兜底'})
        for raw in (b'x' * (flow.LIMIT + 1), b'{', b'[]', b'\xff',
                    b'{"title":"A","title":"B"}', '{"title":"中文"}'.encode('utf-16')):
            with self.subTest(raw=raw[:40]), self.assertRaises(ValueError):
                path.write_bytes(raw)
                self.invoke(['connect', '--input-file', str(path)], {'title': '禁止兜底'})
        self.endpoint.assert_not_called()

    def test_all_feedback_actions_require_matching_receipt(self):
        for action in ('progress', 'decision', 'finish', 'fail'):
            with self.subTest(action=action):
                body = self.body.copy()
                if action == 'decision':
                    body.pop('text')
                    body['decision'] = {'question': '选择发布范围'}
                receipt = {key: body[key] for key in ('runId', 'turn', 'eventId')}
                receipt.update(status='accepted', version=1)
                self.endpoint.return_value = {'receipt': receipt}
                self.assertEqual(self.invoke([action], body), (0, receipt))
                self.assertEqual(json.loads(self.endpoint.call_args.args[0])['request']['action'], action)
                self.endpoint.return_value = {'receipt': dict(receipt, turn='wrong')}
                with self.assertRaisesRegex(RuntimeError, 'eventId=.*--lookup'):
                    self.invoke([action], body)
        self.assertEqual(list((self.root / 'pending').iterdir()), [])

    def test_uncertain_reply_keeps_generated_id_and_never_stages_or_retries(self):
        self.receipt.write_bytes(flow.encode(self.record))
        body = self.body.copy()
        body.pop('eventId')
        for error in (EOFError(), OSError(), {'code': 'unknown', 'error': '结果未确认'}, {'receipt': {}}):
            self.endpoint.reset_mock()
            self.endpoint.side_effect = [error]
            with self.subTest(error=error), self.assertRaisesRegex(RuntimeError, 'eventId=' + 'abcd' * 8 + '.*--lookup'):
                self.invoke(['finish'], body)
            self.endpoint.assert_called_once()
            self.assertEqual(list((self.root / 'pending').iterdir()), [])

    def test_offline_only_registered_feedback_is_staged(self):
        self.endpoint.side_effect = flow.Unavailable
        for args, body in ((['connect'], {'title': '分析'}), (['finish', '--lookup'], self.body)):
            with self.subTest(args=args), self.assertRaises(RuntimeError):
                self.invoke(args, body)
        with self.assertRaises(ValueError):
            self.invoke(['finish'], self.body)
        self.receipt.write_bytes(flow.encode(dict(self.record, binding=dict(self.source, sessionId='ses_other'))))
        with self.assertRaises(ValueError):
            self.invoke(['finish'], self.body)
        self.assertFalse(self.pending.exists())
        self.receipt.write_bytes(flow.encode(self.record))
        for _ in range(2):
            code, reply = self.invoke(['finish'], self.body)
            self.assertEqual((code, reply['status'], reply['eventId']), (2, 'pending', self.body['eventId']))
        with self.assertRaisesRegex(ValueError, '冲突'):
            self.invoke(['finish'], dict(self.body, text='其他内容'))
        saved = json.loads(self.pending.read_bytes())
        self.assertEqual(saved, {'binding': self.source, 'request': {'action': 'finish', 'body': self.body,
                                                                    'lookup': False, 'version': 1}})
        self.assertEqual(list(self.pending.parent.iterdir()), [self.pending])

    @unittest.skipIf(os.name == 'nt', 'Windows 目录权限由网关创建时的 DACL 控制')
    def test_non_private_pending_directory(self):
        self.endpoint.side_effect = flow.Unavailable
        self.receipt.write_bytes(flow.encode(self.record))
        self.pending.parent.chmod(0o755)
        with self.assertRaisesRegex(ValueError, '权限'):
            self.invoke(['finish'], self.body)
        self.assertFalse(self.pending.exists())

    def test_reject_invalid_requests_before_connecting(self):
        for args in (['observe'], ['interrupt'], ['start'], ['connect', '--title', '分析'], ['resume']):
            with self.subTest(args=args), contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.invoke(args, {})
        for args, body in ((['connect'], b'{"title":"A","title":"B"}'), (['connect'], b'x' * (flow.LIMIT + 1)),
                           (['finish'], dict(self.body, turn='../wrong')), (['finish'], dict(self.body, eventId='../wrong')),
                           (['connect', '--lookup'], {'title': '缺少编号'})):
            with self.subTest(args=args), self.assertRaises(ValueError):
                self.invoke(args, body)
        with patch.dict(os.environ, OPENCODE_SESSION_ID='', CODEX_THREAD_ID='', API_PROXY_FLOW_CLIENT='', API_PROXY_FLOW_SESSION_ID=''), self.assertRaises(ValueError):
            self.invoke(['connect'], {'title': '缺少会话'})
        self.endpoint.assert_not_called()

    def test_codex_thread_id_binding(self):
        tid = '01a2a616-f442-7bb3-ab1c-06e4255a8398'
        with patch.dict(os.environ, {
            'API_PROXY_FLOW_CLIENT': 'codex',
            'API_PROXY_FLOW_SESSION_ID': '',
            'CODEX_THREAD_ID': tid,
            'OPENCODE_SESSION_ID': 'ses_outer',
        }):
            bound = flow.binding()
            self.assertEqual((bound['client'], bound['sessionId']), ('codex', tid))
        with patch.dict(os.environ, {
            'API_PROXY_FLOW_CLIENT': '',
            'API_PROXY_FLOW_SESSION_ID': '',
            'CODEX_THREAD_ID': tid,
            'OPENCODE_SESSION_ID': '',
        }):
            bound = flow.binding()
            self.assertEqual((bound['client'], bound['sessionId']), ('codex', tid))

    def test_stage_oserror_reports_unsent_instead_of_unknown_result(self):
        self.endpoint.side_effect = flow.Unavailable
        with patch.object(flow, 'stage', side_effect=PermissionError('sandbox denied')):
            with self.assertRaisesRegex(RuntimeError, '请求未发出') as ctx:
                self.invoke(['finish'], {**self.body, 'text': '完成分析'})
            self.assertNotIn('结果未确认', str(ctx.exception))


if __name__ == '__main__':
    unittest.main()
