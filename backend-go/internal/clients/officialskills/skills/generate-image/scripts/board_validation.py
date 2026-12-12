"""共用的分析板 JSON 字段校验。"""
import math

MANDATORY_TAGS = ("明度基调", "线条定量", "色块层数", "负向形态", "签名禁令")


class DataError(Exception):
    """分析数据不符合输入格式。"""


def number(v, where):
    try:
        value = float(v)
    except (TypeError, ValueError, OverflowError):
        raise DataError("%s 应为数字，实际是 %r" % (where, v))
    if not math.isfinite(value):
        raise DataError("%s 应为有限数字，实际是 %r" % (where, v))
    return value


def point(v, where):
    if not (isinstance(v, (list, tuple)) and len(v) == 2):
        raise DataError("%s 应为 [x, y] 两个百分数，实际是 %r" % (where, v))
    return [number(v[0], where + "[0]"), number(v[1], where + "[1]")]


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


def object(v, where, required=False):
    if v is None and not required:
        return {}
    if not isinstance(v, dict):
        raise DataError("%s 应为对象" % where)
    return v


def objects(v, where):
    return [object(value, "%s[%d]" % (where, i), required=True)
            for i, value in enumerate(items(v, where))]
