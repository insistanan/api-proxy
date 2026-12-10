"""此分析板的画幅与共用绘图接口。"""
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "scripts"))
from board_draw import (
    BG_BOTTOM, BG_TOP, CARD_FILL, CARD_LINE, G, HAIRLINE, NO_END, NO_START,
    PAD, PANEL_FILL, PANEL_LINE, RED, SAGE, SAGE_FILL, SAGE_LINE, SAGE_TEXT,
    SS, TEXT, TEXT_2, TEXT_3, Layer, Pen, QC, Rect, baseline, capsule,
    draw_lines, fit_paragraph, font, rounded_mask, text_width, tracked, wrap,
)
from board_draw import Board as _Board, make_background as _make_background

W, H = 4800, 3200
M = 100
AMBER = (255, 205, 112)


def configure(width, height):
    global W, H
    W, H = int(width), int(height)


class Board(_Board):
    def __init__(self, bg):
        super().__init__(bg, W, H)


def make_background(width=W, height=H):
    return _make_background(width, height)
