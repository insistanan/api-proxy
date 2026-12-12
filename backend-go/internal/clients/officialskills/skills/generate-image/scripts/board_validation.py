"""共用的分析板 JSON 字段校验。"""


class DataError(Exception):
    """分析数据不符合输入格式。"""


def number(v, where):
    try:
        return float(v)
    except (TypeError, ValueError):
        raise DataError("%s 应为数字，实际是 %r" % (where, v))


def box(v, where):
    if not (isinstance(v, (list, tuple)) and len(v) == 4):
        raise DataError("%s 应为 [x0, y0, x1, y1] 四个百分数，实际是 %r" % (where, v))
    return [number(x, where) for x in v]


def text(v, where, required=True, *, nonblank=False):
    if v is None or (nonblank and isinstance(v, str) and not v.strip()):
        if required:
            raise DataError("缺少 %s" % where)
        return ""
    if not isinstance(v, str):
        raise DataError("%s 应为字符串" % where)
    return v.strip()


def items(v, where):
    if v is None:
        return []
    if not isinstance(v, list):
        raise DataError("%s 应为列表" % where)
    return v
