#!/usr/bin/env python3
"""Unit tests for the pure parts of the 9front VM MCP server.

These do not start QEMU.  The boot and window paths need the real VM and are
exercised by test_client.py against a running server.
"""

import os
import struct
import tempfile
import unittest
import zlib

import server


class KeysTest(unittest.TestCase):
    def test_plain_and_shifted(self):
        self.assertEqual(
            server.keys_for("A#~\n"),
            ["shift-a", "shift-3", "shift-grave_accent", "ret"])

    def test_punctuation(self):
        self.assertEqual(
            server.keys_for("<>[]=&/"),
            ["shift-comma", "shift-dot", "bracket_left", "bracket_right",
             "equal", "shift-7", "slash"])

    def test_rejects_unknown(self):
        with self.assertRaises(ValueError):
            server.keys_for("\u00e9")


class CleanOutputTest(unittest.TestCase):
    def test_silent_shell_keeps_first_line(self):
        # The COM1 shell is not a tty, so it does not echo the command.
        text = "hello\n__m__ 0\n"
        self.assertEqual(server.clean_output(text, "echo hello", "__m__"),
                         "hello")

    def test_interactive_echo_is_removed(self):
        text = "term% echo hi\r\nhi\r\n__m__ 0\r\n"
        self.assertEqual(server.clean_output(text, "echo hi", "__m__"),
                         "hi")

    def test_marker_echo_is_removed(self):
        text = "term% echo __m__ $status\r\n__m__ 0\r\n"
        self.assertEqual(server.clean_output(text, "echo hi", "__m__"), "")

    def test_trailing_prompt_is_removed(self):
        text = "hi\nterm% "
        self.assertEqual(server.clean_output(text, "echo hi", "__m__"), "hi")

    def test_empty(self):
        self.assertEqual(server.clean_output("", "echo hi", "__m__"), "")


class PngTest(unittest.TestCase):
    def test_ppm_to_png(self):
        ppm = b"P6\n2 1\n255\n" + bytes([255, 0, 0, 0, 255, 0])
        d = tempfile.mkdtemp(prefix="p9wl-test-")
        src = os.path.join(d, "t.ppm")
        dst = os.path.join(d, "t.png")
        with open(src, "wb") as f:
            f.write(ppm)
        server.ppm_to_png(src, dst)
        with open(dst, "rb") as f:
            data = f.read()
        self.assertEqual(data[:8], b"\x89PNG\r\n\x1a\n")
        w, h = struct.unpack(">II", data[16:24])
        self.assertEqual((w, h), (2, 1))
        # The IDAT payload must decompress to two RGB rows with filter bytes.
        idat = data[data.index(b"IDAT") + 4:]
        raw = zlib.decompress(idat[:idat.index(b"IEND") - 8])
        self.assertEqual(raw, b"\x00\xff\x00\x00\x00\xff\x00")


if __name__ == "__main__":
    unittest.main()
