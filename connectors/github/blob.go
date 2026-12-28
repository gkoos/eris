package github

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"strings"

	"github.com/gkoos/eris-connectors/acquire"
)

// spoolMemoryLimit is where a blob spills to a temporary file. A variable so tests can lower
// it.
var spoolMemoryLimit = int64(1 << 20)

// Blob is the content of one file, readable at any offset and held in memory or a temporary
// file. Close removes the temporary file.
type Blob struct {
	// SHA is the blob id the content was read at.
	SHA    string
	size   int64
	memory *bytes.Reader
	file   *os.File
	dir    string
	closed bool
}

// Size is the number of bytes the blob holds.
func (b *Blob) Size() int64 { return b.size }

// Read reads the content in order, and fails with os.ErrClosed after Close.
func (b *Blob) Read(p []byte) (int, error) {
	if b.closed {
		return 0, os.ErrClosed
	}
	if b.file != nil {
		return b.file.Read(p)
	}

	return b.memory.Read(p)
}

// ReadAt reads the content at an offset, and fails with os.ErrClosed after Close.
func (b *Blob) ReadAt(p []byte, off int64) (int, error) {
	if b.closed {
		return 0, os.ErrClosed
	}
	if b.file != nil {
		return b.file.ReadAt(p, off)
	}

	return b.memory.ReadAt(p, off)
}

// Close releases the content and removes the temporary file it was spooled to.
func (b *Blob) Close() error {
	if b.closed {
		return nil
	}
	b.closed = true

	var err error
	if b.file != nil {
		err = b.file.Close()
		b.file = nil
	}
	if b.dir != "" {
		if removeErr := os.RemoveAll(b.dir); err == nil {
			err = removeErr
		}
		b.dir = ""
	}

	return err
}

// Open reads one blob, failing with acquire.ErrTooLarge past maxSize. A failed response is an
// *acquire.ItemError; a transport failure is an *acquire.SourceError.
func (c *Client) Open(ctx context.Context, repo string, blobSHA string, maxSize int64) (*Blob, error) {
	if err := checkRepo(repo); err != nil {
		return nil, c.sourceFailure(repo, err)
	}
	blobSHA = strings.TrimSpace(blobSHA)
	if blobSHA == "" {
		return nil, c.sourceFailure(repo, errors.New("blob id is empty"))
	}

	response, err := c.get(ctx, blobPath(repo, blobSHA), acceptRaw, itemRequest, blobSHA)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()

	return c.spool(ctx, response.Body, blobSHA, maxSize)
}

// spool reads a blob into memory, spilling to a temporary file past spoolMemoryLimit.
func (c *Client) spool(ctx context.Context, body io.Reader, blobSHA string, maxSize int64) (*Blob, error) {
	blob := &Blob{SHA: blobSHA}
	limit := int64(math.MaxInt64)
	if maxSize > 0 {
		limit = maxSize
	}

	var memory bytes.Buffer
	target := io.Writer(&memory)
	written := int64(0)
	chunk := make([]byte, 32*1024)

	for {
		if err := ctx.Err(); err != nil {
			_ = blob.Close()
			return nil, c.sourceFailure(blobSHA, err)
		}

		n, readErr := body.Read(chunk)
		if n > 0 {
			written += int64(n)
			if written > limit {
				_ = blob.Close()
				return nil, c.itemFailure(blobSHA, acquire.ErrTooLarge)
			}
			if blob.file == nil && int64(memory.Len())+int64(n) > spoolMemoryLimit {
				if err := blob.spill(&memory); err != nil {
					_ = blob.Close()
					return nil, c.itemFailure(blobSHA, err)
				}
				target = blob.file
			}
			if _, err := target.Write(chunk[:n]); err != nil {
				_ = blob.Close()
				return nil, c.itemFailure(blobSHA, err)
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			_ = blob.Close()
			// The stream broke mid-blob: a transport failure, which is scoped to the source.
			return nil, c.sourceFailure(blobSHA, readErr)
		}
	}

	blob.size = written
	if blob.file == nil {
		blob.memory = bytes.NewReader(memory.Bytes())

		return blob, nil
	}
	if _, err := blob.file.Seek(0, io.SeekStart); err != nil {
		_ = blob.Close()
		return nil, c.itemFailure(blobSHA, err)
	}

	return blob, nil
}

// spill moves what was read so far into a temporary file and starts writing there.
func (b *Blob) spill(memory *bytes.Buffer) error {
	dir, err := os.MkdirTemp("", "eris-connectors-github-")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "blob-")
	if err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	b.dir, b.file = dir, file
	_, err = file.Write(memory.Bytes())

	return err
}
