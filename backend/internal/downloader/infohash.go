package downloader

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // BitTorrent v1 info hashes are SHA-1 by definition.
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// maxBencodeDepth bounds list/dict nesting so a hostile file can't exhaust the
// stack. Real .torrent files nest a handful of levels (v2 file trees more, but
// nowhere near this).
const maxBencodeDepth = 512

// TorrentInfoHash returns the info hash of a .torrent file as 40 lowercase hex
// characters — the value qBittorrent reports as a torrent's hash.
//
// For a v1 or hybrid torrent that is the v1 hash: the SHA-1 of the bencoded
// info dictionary, exactly as its bytes appear in the file. A v2-only torrent
// (meta version 2 and no v1 piece list) has no v1 hash; qBittorrent identifies
// it by its SHA-256 info hash truncated to 40 hex characters, which is what is
// returned for it.
//
// Pure: malformed bencode, a top level that isn't a dictionary, or a missing
// info dictionary is an error, never a hash.
func TorrentInfoHash(data []byte) (string, error) {
	top, _, err := scanDict(data, 0, 0)
	if err != nil {
		return "", fmt.Errorf("parse torrent: %w", err)
	}
	info, ok := top["info"]
	if !ok {
		return "", fmt.Errorf("parse torrent: no info dictionary")
	}
	raw := data[info.start:info.end]
	if raw[0] != 'd' {
		return "", fmt.Errorf("parse torrent: info is not a dictionary")
	}
	fields, _, err := scanDict(data, info.start, 1)
	if err != nil {
		return "", fmt.Errorf("parse torrent info: %w", err)
	}

	_, hasV1Pieces := fields["pieces"]
	if mv, ok := fields["meta version"]; ok && !hasV1Pieces && string(data[mv.start:mv.end]) == "i2e" {
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:])[:40], nil
	}
	sum := sha1.Sum(raw) //nolint:gosec // see import
	return hex.EncodeToString(sum[:]), nil
}

// span is the [start, end) byte range of one bencoded value.
type span struct{ start, end int }

// scanDict reads the dictionary starting at data[i] and returns each key's
// value span, plus the index just past the dictionary.
func scanDict(data []byte, i, depth int) (map[string]span, int, error) {
	if i >= len(data) || data[i] != 'd' {
		return nil, 0, fmt.Errorf("expected dictionary at offset %d", i)
	}
	if depth > maxBencodeDepth {
		return nil, 0, fmt.Errorf("nesting deeper than %d", maxBencodeDepth)
	}
	out := map[string]span{}
	i++
	for {
		if i >= len(data) {
			return nil, 0, fmt.Errorf("unterminated dictionary")
		}
		if data[i] == 'e' {
			return out, i + 1, nil
		}
		keyStart, next, err := scanString(data, i)
		if err != nil {
			return nil, 0, fmt.Errorf("dictionary key: %w", err)
		}
		key := string(data[keyStart:next])
		end, err := skipValue(data, next, depth+1)
		if err != nil {
			return nil, 0, err
		}
		out[key] = span{next, end}
		i = end
	}
}

// skipValue returns the index just past the bencoded value at data[i].
func skipValue(data []byte, i, depth int) (int, error) {
	if i >= len(data) {
		return 0, fmt.Errorf("unexpected end of data")
	}
	if depth > maxBencodeDepth {
		return 0, fmt.Errorf("nesting deeper than %d", maxBencodeDepth)
	}
	switch c := data[i]; {
	case c == 'i':
		end := bytes.IndexByte(data[i+1:], 'e')
		if end < 1 {
			return 0, fmt.Errorf("malformed integer at offset %d", i)
		}
		for j, d := range data[i+1 : i+1+end] {
			if (d < '0' || d > '9') && (d != '-' || j != 0) {
				return 0, fmt.Errorf("malformed integer at offset %d", i)
			}
		}
		return i + 1 + end + 1, nil
	case c == 'l':
		i++
		for {
			if i >= len(data) {
				return 0, fmt.Errorf("unterminated list")
			}
			if data[i] == 'e' {
				return i + 1, nil
			}
			next, err := skipValue(data, i, depth+1)
			if err != nil {
				return 0, err
			}
			i = next
		}
	case c == 'd':
		_, end, err := scanDict(data, i, depth)
		return end, err
	case c >= '0' && c <= '9':
		_, end, err := scanString(data, i)
		return end, err
	default:
		return 0, fmt.Errorf("unexpected byte %q at offset %d", c, i)
	}
}

// scanString reads the length-prefixed string at data[i] and returns the start
// of its contents and the index just past it.
func scanString(data []byte, i int) (int, int, error) {
	colon := bytes.IndexByte(data[i:], ':')
	if colon < 1 {
		return 0, 0, fmt.Errorf("malformed string at offset %d", i)
	}
	n := 0
	for _, d := range data[i : i+colon] {
		if d < '0' || d > '9' {
			return 0, 0, fmt.Errorf("malformed string length at offset %d", i)
		}
		n = n*10 + int(d-'0')
		if n > len(data) {
			return 0, 0, fmt.Errorf("string at offset %d runs past the end", i)
		}
	}
	start := i + colon + 1
	if start+n > len(data) {
		return 0, 0, fmt.Errorf("string at offset %d runs past the end", i)
	}
	return start, start + n, nil
}
