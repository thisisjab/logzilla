package sstable

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/thisisjab/logzilla/entity"
)

// DefaultIndexStride defines the default record interval for sparse index entries.
const DefaultIndexStride = 64

var (
	ErrCorruptIndexEntry = errors.New("corrupt sstable index entry")
)

// IndexEntry represents a sparse index entry pointing to a data record offset.
type IndexEntry struct {
	Key    []byte
	Offset uint64
}

// BuildIndexKey builds the concatenated binary index key from a LogRecord based on indexFields.
func BuildIndexKey(r entity.LogRecord, fields [4]byte) []byte {
	var buf bytes.Buffer
	var scratch [8]byte // TODO: what is the scratch field

	for _, f := range fields {
		if f == FieldIDUnused {
			break
		}
		switch f {
		case FieldIDTimestamp:
			binary.BigEndian.PutUint64(scratch[:8], uint64(r.Timestamp))
			buf.Write(scratch[:8])
		case FieldIDLevel:
			buf.WriteByte(byte(r.Level))
		case FieldIDCollector:
			binary.BigEndian.PutUint16(scratch[:2], uint16(len(r.CollectorName)))
			buf.Write(scratch[:2])
			buf.WriteString(r.CollectorName)
		case FieldIDNodeName:
			binary.BigEndian.PutUint16(scratch[:2], uint16(len(r.NodeName)))
			buf.Write(scratch[:2])
			buf.WriteString(r.NodeName)
		case FieldIDNodeID:
			buf.Write(r.NodeID[:])
		case FieldIDULID:
			buf.Write(r.ID[:])
		}
	}
	return buf.Bytes()
}

// LeadingFieldChanged returns whether the leading index field value changed between prev and curr.
func LeadingFieldChanged(prev, curr entity.LogRecord, leadingID byte) bool {
	switch leadingID {
	case FieldIDTimestamp:
		return prev.Timestamp != curr.Timestamp
	case FieldIDLevel:
		return prev.Level != curr.Level
	case FieldIDCollector:
		return prev.CollectorName != curr.CollectorName
	case FieldIDNodeName:
		return prev.NodeName != curr.NodeName
	case FieldIDNodeID:
		return prev.NodeID != curr.NodeID
	case FieldIDULID:
		return prev.ID != curr.ID
	default:
		return false
	}
}

// EncodeIndexEntries serializes a slice of IndexEntry structs into binary format.
// Each entry format: key bytes | offset (u64 big-endian).
func EncodeIndexEntries(entries []IndexEntry) []byte {
	var buf bytes.Buffer
	var scratch [8]byte

	for _, e := range entries {
		buf.Write(e.Key)
		binary.BigEndian.PutUint64(scratch[:8], e.Offset)
		buf.Write(scratch[:8])
	}

	return buf.Bytes()
}

// DecodeIndexEntries parses binary index data back into a slice of IndexEntry structs.
func DecodeIndexEntries(data []byte, fields [4]byte) ([]IndexEntry, error) {
	var entries []IndexEntry
	offset := 0

	for offset < len(data) {
		keyStart := offset
		for _, f := range fields {
			if f == FieldIDUnused {
				break
			}
			switch f {
			case FieldIDTimestamp:
				offset += 8 // TODO: magic numbers are not appreciated in my code base - do it for other offset code as well - i think it would be for the best if we add a simple derscription where does this offset come from
			case FieldIDLevel:
				offset += 1
			case FieldIDCollector, FieldIDNodeName:
				if offset+2 > len(data) {
					return nil, ErrCorruptIndexEntry
				}
				strLen := int(binary.BigEndian.Uint16(data[offset : offset+2]))
				offset += 2 + strLen
			case FieldIDNodeID, FieldIDULID:
				offset += 16
			default:
				return nil, fmt.Errorf("%w: unknown field id %d", ErrCorruptIndexEntry, f)
			}
			if offset > len(data) {
				return nil, ErrCorruptIndexEntry
			}
		}

		keyLen := offset - keyStart
		key := make([]byte, keyLen)
		copy(key, data[keyStart:offset])

		if offset+8 > len(data) {
			return nil, ErrCorruptIndexEntry
		}
		entryOffset := binary.BigEndian.Uint64(data[offset : offset+8])
		offset += 8

		entries = append(entries, IndexEntry{
			Key:    key,
			Offset: entryOffset,
		})
	}

	return entries, nil
}
