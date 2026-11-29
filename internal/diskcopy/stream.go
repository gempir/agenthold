package diskcopy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// A sparse stream carries one disk image file between hosts: only its
// allocated, non-zero data travels, and the receiver recreates the holes.
//
//	header:  magic (8 bytes) | file size (u64)
//	extent:  offset (u64) | length (u32, 1..maxExtent) | data
//	trailer: offset = endMarker (u64) | length 0 (u32) | SHA-256 (32 bytes)
//
// Extents are in increasing offset order and do not overlap. The digest covers
// every extent's offset, length and data, so a truncated, reordered or corrupted
// stream is refused.
const (
	streamMagic = "AHDISK01"
	endMarker   = ^uint64(0)
	maxExtent   = 4 << 20
)

// ErrCorruptStream is returned when a sparse stream is malformed or does not
// match its digest.
var ErrCorruptStream = errors.New("corrupt disk stream")

// StreamInfo describes the file a sparse stream carries.
type StreamInfo struct {
	// Size is the file's apparent size.
	Size int64
	// DataBytes is how much data the stream carries (approximately: all-zero
	// blocks inside allocated extents are skipped). It is what progress counts.
	DataBytes int64
}

// Inspect reports what a sparse stream of src would carry, without reading its
// data: DataBytes is the allocated space (st_blocks), an upper bound.
func Inspect(src string) (StreamInfo, error) {
	var st unix.Stat_t
	if err := unix.Stat(src, &st); err != nil {
		return StreamInfo{}, &os.PathError{Op: "stat", Path: src, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return StreamInfo{}, fmt.Errorf("%s is not a regular file", src)
	}
	return StreamInfo{Size: st.Size, DataBytes: min(st.Blocks*512, st.Size)}, nil
}

type extentWriter struct {
	w   io.Writer
	sum hash.Hash
	hdr [12]byte
}

func (e *extentWriter) extent(off int64, b []byte) error {
	binary.BigEndian.PutUint64(e.hdr[:8], uint64(off))
	binary.BigEndian.PutUint32(e.hdr[8:], uint32(len(b)))
	e.sum.Write(e.hdr[:])
	e.sum.Write(b)
	if _, err := e.w.Write(e.hdr[:]); err != nil {
		return err
	}
	_, err := e.w.Write(b)
	return err
}

// WriteStream writes src as a sparse stream to w. It checks ctx between
// chunks. src must not change while it is read.
func WriteStream(ctx context.Context, src string, w io.Writer) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", src)
	}
	size := st.Size()
	var header [16]byte
	copy(header[:8], streamMagic)
	binary.BigEndian.PutUint64(header[8:], uint64(size))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	ew := &extentWriter{w: w, sum: sha256.New()}
	buf := make([]byte, chunkSize)
	for off := int64(0); off < size; {
		data, err := in.Seek(off, unix.SEEK_DATA)
		if errors.Is(err, unix.ENXIO) {
			break // only a hole left
		} else if err != nil {
			data = off // no hole support: everything is data
		}
		end := size
		if hole, err := in.Seek(data, unix.SEEK_HOLE); err == nil && hole < size {
			end = hole
		}
		for pos := data; pos < end; {
			if err := ctx.Err(); err != nil {
				return err
			}
			chunk := buf[:min(int64(len(buf)), end-pos)]
			n, err := in.ReadAt(chunk, pos)
			if n == 0 && err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			if n == 0 {
				return fmt.Errorf("read %s at offset %d: %w", src, pos, io.ErrUnexpectedEOF)
			}
			if err := writeRuns(ew, chunk[:n], pos); err != nil {
				return err
			}
			pos += int64(n)
		}
		off = end
	}
	if err := checkSize(in, size); err != nil {
		return err
	}
	var trailer [12 + sha256.Size]byte
	binary.BigEndian.PutUint64(trailer[:8], endMarker)
	copy(trailer[12:], ew.sum.Sum(nil))
	_, err = w.Write(trailer[:])
	return err
}

// writeRuns sends the non-zero blocks of b (at file offset off) as extents.
func writeRuns(ew *extentWriter, b []byte, off int64) error {
	runStart := -1
	for i := 0; i < len(b); i += blockSize {
		if !isZero(b[i:min(i+blockSize, len(b))]) {
			if runStart < 0 {
				runStart = i
			}
			continue
		}
		if runStart >= 0 {
			if err := ew.extent(off+int64(runStart), b[runStart:i]); err != nil {
				return err
			}
			runStart = -1
		}
	}
	if runStart >= 0 {
		return ew.extent(off+int64(runStart), b[runStart:])
	}
	return nil
}

// ReadStream creates dst (mode 0600, which must not exist) from the sparse
// stream r. progress, if set, is called with the data bytes received so far.
// The file is complete and synced when ReadStream returns nil; on any error,
// including cancellation and a digest mismatch, dst is removed. maxSize bounds
// the file size the stream may announce (0: no bound).
func ReadStream(ctx context.Context, r io.Reader, dst string, maxSize int64, progress func(int64)) (info StreamInfo, err error) {
	var header [16]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return info, fmt.Errorf("%w: header: %v", ErrCorruptStream, err)
	}
	if string(header[:8]) != streamMagic {
		return info, fmt.Errorf("%w: not a disk stream", ErrCorruptStream)
	}
	size := binary.BigEndian.Uint64(header[8:])
	if size > 1<<50 || (maxSize > 0 && size > uint64(maxSize)) {
		return info, fmt.Errorf("%w: disk of %d bytes is too large", ErrCorruptStream, size)
	}
	info.Size = int64(size)
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return info, err
	}
	defer func() {
		err = errors.Join(err, out.Close())
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	if err = out.Truncate(info.Size); err != nil {
		return info, err
	}
	sum := sha256.New()
	buf := make([]byte, maxExtent)
	var hdr [12]byte
	next := int64(0) // extents must start at or after this offset
	for {
		if err = ctx.Err(); err != nil {
			return info, err
		}
		if _, err = io.ReadFull(r, hdr[:]); err != nil {
			return info, fmt.Errorf("%w: extent header: %v", ErrCorruptStream, err)
		}
		off, n := binary.BigEndian.Uint64(hdr[:8]), binary.BigEndian.Uint32(hdr[8:])
		if off == endMarker && n == 0 {
			break
		}
		if n == 0 || n > maxExtent || off > size || uint64(n) > size-off || int64(off) < next {
			return info, fmt.Errorf("%w: bad extent at offset %d (%d bytes)", ErrCorruptStream, off, n)
		}
		data := buf[:n]
		if _, err = io.ReadFull(r, data); err != nil {
			return info, fmt.Errorf("%w: extent data: %v", ErrCorruptStream, err)
		}
		sum.Write(hdr[:])
		sum.Write(data)
		if _, err = out.WriteAt(data, int64(off)); err != nil {
			return info, err
		}
		next = int64(off) + int64(n)
		info.DataBytes += int64(n)
		if progress != nil {
			progress(info.DataBytes)
		}
	}
	var digest [sha256.Size]byte
	if _, err = io.ReadFull(r, digest[:]); err != nil {
		return info, fmt.Errorf("%w: trailer: %v", ErrCorruptStream, err)
	}
	if !bytes.Equal(digest[:], sum.Sum(nil)) {
		return info, fmt.Errorf("%w: digest mismatch", ErrCorruptStream)
	}
	return info, out.Sync()
}
