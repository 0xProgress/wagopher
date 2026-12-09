// SPDX-License-Identifier: AGPL-3.0-only

package cache

import (
	"errors"
	"io"

	"go.mau.fi/whatsmeow"
)

type limitedFile struct {
	whatsmeow.File
	maxBytes int64
}

func (f *limitedFile) Write(data []byte) (int, error) {
	position, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if position < 0 || int64(len(data)) > f.maxBytes-position {
		return 0, errors.New("media file size limit exceeded")
	}
	return f.File.Write(data)
}

func (f *limitedFile) WriteAt(data []byte, offset int64) (int, error) {
	if offset < 0 || offset > f.maxBytes || int64(len(data)) > f.maxBytes-offset {
		return 0, errors.New("media file size limit exceeded")
	}
	return f.File.WriteAt(data, offset)
}

func (f *limitedFile) Truncate(size int64) error {
	if size < 0 || size > f.maxBytes {
		return errors.New("media file size limit exceeded")
	}
	return f.File.Truncate(size)
}

var _ whatsmeow.File = (*limitedFile)(nil)
