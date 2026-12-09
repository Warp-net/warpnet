// Package jurisdiction provides embedded country borders for offline lookups.
package jurisdiction

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
)

//go:embed bin/countries.bin.gz
var compressed []byte

// GetBorders returns a fresh copy of the country borders.
func GetBorders() ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()

	return io.ReadAll(reader)
}
