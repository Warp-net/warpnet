// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package radio

import (
	"bufio"
	"io"
)

// The stream API of Meshtastic, the same over serial and TCP: 0x94 0xC3, a
// big-endian 16-bit length, then a ToRadio or FromRadio protobuf.
const (
	start1      = 0x94
	start2      = 0xc3
	maxFrameLen = 512
	maxLogLine  = 1024
)

const ErrFrameTooLarge Error = "radio: frame too large"

func writeFrame(w io.Writer, payload []byte) error {
	if len(payload) > maxFrameLen {
		return ErrFrameTooLarge
	}
	b := make([]byte, 0, 4+len(payload))
	b = append(b, start1, start2, byte(len(payload)>>8), byte(len(payload)))
	b = append(b, payload...)
	_, err := w.Write(b)
	return err
}

// frameReader finds frames in the stream. Bytes between frames are the
// firmware's debug output on serial; they are passed to onLog line by line.
type frameReader struct {
	r     *bufio.Reader
	line  []byte
	onLog func(string)
}

func newFrameReader(r io.Reader, onLog func(string)) *frameReader {
	return &frameReader{r: bufio.NewReader(r), onLog: onLog}
}

func (f *frameReader) next() ([]byte, error) {
	for {
		b, err := f.r.ReadByte()
		if err != nil {
			return nil, err
		}
		if b != start1 {
			f.logByte(b)
			continue
		}
		b, err = f.r.ReadByte()
		if err != nil {
			return nil, err
		}
		if b != start2 {
			_ = f.r.UnreadByte() // it may open the next frame
			continue
		}
		var hdr [2]byte
		if _, err := io.ReadFull(f.r, hdr[:]); err != nil {
			return nil, err
		}
		n := int(hdr[0])<<8 | int(hdr[1])
		if n > maxFrameLen {
			continue // corrupted header: look for the next start
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(f.r, payload); err != nil {
			return nil, err
		}
		return payload, nil
	}
}

func (f *frameReader) logByte(b byte) {
	if b == '\n' || len(f.line) >= maxLogLine {
		if len(f.line) > 0 && f.onLog != nil {
			f.onLog(string(f.line))
		}
		f.line = f.line[:0]
		return
	}
	if b != '\r' {
		f.line = append(f.line, b)
	}
}
