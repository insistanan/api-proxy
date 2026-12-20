"""Skill 4.0 本机协议用例。模拟网关传输，文件只写临时目录。"""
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

    def test_frame_short_reads_and_writes(self):
        reply = {'receipt': {'version': 1, 'status': 'registered'}}
        data = flow.encode(reply)
        wire = FragmentedChannel(struct.pack('>I', len(data)) + data)
        payload = flow.encode({'text': '本机请求'})
        self.assertEqual(flow.exchange(wire, payload), reply)
        self.assertEqual(wire.sent, struct.pack('>I', len(payload)) + payload)
        for response in (b'', struct.pack('>I', 2) + b'{', struct.pack('>I', 65537), bytes(4)):
            with self.subTest(response=response), self.assertRaises((ValueError, EOFError)):
                flow.exchange(FragmentedChannel(response), payload)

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
        with patch.dict(os.environ, OPENCODE_SESSION_ID=''), self.assertRaises(ValueError):
            self.invoke(['connect'], {'title': '缺少会话'})
        self.endpoint.assert_not_called()


if __name__ == '__main__':
    unittest.main()
