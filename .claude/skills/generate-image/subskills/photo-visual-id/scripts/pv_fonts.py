"""复用生图技能的字体解析。"""
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
from board_fonts import font, has_cjk, text_width
