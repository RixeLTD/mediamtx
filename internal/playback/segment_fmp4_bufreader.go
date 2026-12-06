package playback

import (
	"errors"
	"io"
)

// segmentFMP4MuxParts reads every box header and every trun entry with a separate
// Read of a few bytes. On an *os.File each Read is a system call: a segment with 1 s
// parts costs thousands of calls per minute of video, which is slow even from the
// cache and very slow on a busy hard disk.
//
// bufReader serves those small reads from a buffer filled with a single ReadAt,
// and turns seeks over mdat into a change of position without system calls.
// Small ReadAt calls inside the buffer (the mdat header after a moof) are served
// from it too; other ReadAt calls (sample payloads) go to the underlying reader.
//
// The buffer is large enough to hold several parts: on a hard disk that is
// also busy recording, the cost is the number of reads, not their size.
//
// A request covers several segments, each one with its own bufReader: with
// format=mp4, sample payloads are read through ReadAt of that reader after all
// segments have been parsed. The buffer is shared by the readers of a request,
// so that a request allocates it once. Only the reader that filled it last can
// use its content.

const bufReaderSize = 4 * 1024 * 1024

type bufReaderBuffer struct {
	data  []byte
	owner *bufReader
}

func newBufReaderBuffer() *bufReaderBuffer {
	return &bufReaderBuffer{data: make([]byte, bufReaderSize)}
}

type bufReader struct {
	r        readSeekerAt
	started  bool // pos has been taken from r
	pos      int64
	buf      *bufReaderBuffer
	bufStart int64
	bufLen   int
}

func newBufReader(r readSeekerAt, buf *bufReaderBuffer) *bufReader {
	return &bufReader{r: r, buf: buf}
}

// start takes the position of the underlying reader, where the caller has left it.
func (b *bufReader) start() error {
	if b.started {
		return nil
	}
	pos, err := b.r.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	b.pos = pos
	b.started = true
	return nil
}

func (b *bufReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	if err := b.start(); err != nil {
		return 0, err
	}

	// another reader has filled the buffer since
	if b.buf.owner != b {
		b.bufLen = 0
	}

	if b.pos < b.bufStart || b.pos >= b.bufStart+int64(b.bufLen) {
		// large reads skip the buffer
		if len(p) >= len(b.buf.data) {
			n, err := b.r.ReadAt(p, b.pos)
			b.pos += int64(n)
			if n > 0 && errors.Is(err, io.EOF) {
				err = nil
			}
			return n, err
		}

		n, err := b.r.ReadAt(b.buf.data, b.pos)
		b.buf.owner = b
		b.bufStart = b.pos
		b.bufLen = n
		if n == 0 {
			if err == nil {
				err = io.EOF
			}
			return 0, err
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
	}

	n := copy(p, b.buf.data[b.pos-b.bufStart:b.bufLen])
	b.pos += int64(n)
	return n, nil
}

func (b *bufReader) Seek(offset int64, whence int) (int64, error) {
	if err := b.start(); err != nil {
		return 0, err
	}

	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = b.pos + offset
	case io.SeekEnd:
		end, err := b.r.Seek(0, io.SeekEnd)
		if err != nil {
			return 0, err
		}
		abs = end + offset
	default:
		return 0, errors.New("invalid whence")
	}
	if abs < 0 {
		return 0, errors.New("negative position")
	}
	b.pos = abs
	return abs, nil
}

func (b *bufReader) ReadAt(p []byte, off int64) (int, error) {
	if b.buf.owner == b && off >= b.bufStart && off+int64(len(p)) <= b.bufStart+int64(b.bufLen) {
		return copy(p, b.buf.data[off-b.bufStart:]), nil
	}
	return b.r.ReadAt(p, off)
}
