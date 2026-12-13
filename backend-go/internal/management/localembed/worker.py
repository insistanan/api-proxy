import json
import sys
from pathlib import Path

import numpy as np
from tokenizers import Tokenizer
from onnxruntime import InferenceSession, SessionOptions

root = Path(sys.argv[1])
name = root.name
tokenizer = Tokenizer.from_file(str(root / 'tokenizer.json'))
tokenizer.enable_truncation(max_length=256 if name == 'all-MiniLM-L6-v2' else 512)
tokenizer.enable_padding(pad_id=tokenizer.token_to_id('<pad>' if name.startswith('multilingual') else '[PAD]'))
options = SessionOptions()
options.intra_op_num_threads = 4
session = InferenceSession(str(root / 'model_quantized.onnx'), options, providers=['CPUExecutionProvider'])


def embed(texts, query):
    prefix = ''
    if name.startswith('multilingual'):
        prefix = 'query: ' if query else 'passage: '
    elif query and name.startswith('bge-small-zh'):
        prefix = '为这个句子生成表示以用于检索相关文章：'
    elif query and name.startswith('bge-small-en'):
        prefix = 'Represent this sentence for searching relevant passages: '
    enc = tokenizer.encode_batch([prefix + text for text in texts])
    ids = np.asarray([x.ids for x in enc], dtype=np.int64)
    mask = np.asarray([x.attention_mask for x in enc], dtype=np.int64)
    values = dict(input_ids=ids, attention_mask=mask, token_type_ids=np.zeros_like(ids))
    hidden = session.run(None, {x.name: values[x.name] for x in session.get_inputs()})[0]
    if hidden.ndim == 2:
        vectors = hidden
    elif name.startswith('bge'):
        vectors = hidden[:, 0]
    else:
        vectors = (hidden * mask[..., None]).sum(1) / mask.sum(1, keepdims=True)
    vectors /= np.linalg.norm(vectors, axis=1, keepdims=True)
    return {'vectors': vectors.tolist(), 'tokens': int(mask.sum())}


for line in sys.stdin:
    req = json.loads(line)
    print(json.dumps(embed(req['texts'], req['query']), allow_nan=False), flush=True)
