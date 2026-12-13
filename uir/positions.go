package uir

import (
	"fmt"
	"unicode/utf8"

	"github.com/flanksource/repomap/deps"
)

// lineStarts are the byte offsets at which each one-based line of source begins.
func lineStarts(source []byte) []int {
	starts := []int{0}
	for i, b := range source {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// byteOffset converts a one-based line and one-based UTF-16 column to a byte offset in source.
// The column may address the position of the line terminator (or end of file) but not beyond it.
func byteOffset(source []byte, starts []int, line, column int) (int, error) {
	if line < 1 || line > len(starts) || column < 1 {
		return 0, fmt.Errorf("position %d:%d is outside the %d-line source", line, column, len(starts))
	}
	offset, units := starts[line-1], 0
	for units < column-1 {
		if offset >= len(source) || source[offset] == '\n' {
			return 0, fmt.Errorf("column %d is beyond the end of line %d", column, line)
		}
		r, size := utf8.DecodeRune(source[offset:])
		units += utf16Units(r)
		offset += size
	}
	if units != column-1 {
		return 0, fmt.Errorf("column %d of line %d splits a UTF-16 surrogate pair", column, line)
	}
	return offset, nil
}

func utf16Units(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

// span resolves a location to its uir range and byte span within source.
func span(location deps.Location, source []byte, starts []int) (Range, ByteSpan, error) {
	start, err := byteOffset(source, starts, location.StartLine, location.StartColumn)
	if err != nil {
		return Range{}, ByteSpan{}, fmt.Errorf("%s start: %w", location.File, err)
	}
	end, err := byteOffset(source, starts, location.EndLine, location.EndColumn)
	if err != nil {
		return Range{}, ByteSpan{}, fmt.Errorf("%s end: %w", location.File, err)
	}
	if end <= start {
		return Range{}, ByteSpan{}, fmt.Errorf("%s location %d:%d-%d:%d is empty", location.File, location.StartLine, location.StartColumn, location.EndLine, location.EndColumn)
	}
	return Range{location.StartLine, location.StartColumn, location.EndLine, location.EndColumn}, ByteSpan{start, end}, nil
}
