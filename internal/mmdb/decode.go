// Package mmdb implements a minimal MaxMind DB reader using only stdlib.
// All functions use concrete types — no interface{} — for Yaegi compatibility.
package mmdb

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const maxMMDBDepth = 32

// MaxMind DB type codes (high 3 bits of control byte).
const (
	mmdbTypeExtended = 0
	mmdbTypePointer  = 1
	mmdbTypeString   = 2
	mmdbTypeDouble   = 3
	mmdbTypeBytes    = 4
	mmdbTypeUint16   = 5
	mmdbTypeUint32   = 6
	mmdbTypeMap      = 7
	// Extended types: second control byte value + 7.
	mmdbTypeInt32   = 8
	mmdbTypeUint64  = 9
	mmdbTypeUint128 = 10
	mmdbTypeArray   = 11
	mmdbTypeCache   = 12
	mmdbTypeEnd     = 13
	mmdbTypeBool    = 14
	mmdbTypeFloat   = 15
)

// readCtrl reads the type code and low 5 bits from the control byte at offset,
// handling the extended-type second byte. Returns typeCode, low5, next offset.
func readCtrl(data []byte, offset int) (typeCode int, low5 byte, next int, err error) {
	if offset < 0 || offset >= len(data) {
		return 0, 0, offset, fmt.Errorf("mmdb: read past end at offset %d", offset)
	}
	ctrl := data[offset]
	next = offset + 1
	typeCode = int(ctrl >> 5)
	low5 = ctrl & 0x1f
	if typeCode == mmdbTypeExtended {
		if next >= len(data) {
			return 0, 0, next, errors.New("mmdb: truncated extended type byte")
		}
		typeCode = int(data[next]) + 7
		next++
	}
	return typeCode, low5, next, nil
}

// readSize decodes the variable-length payload size that follows a control byte.
func readSize(data []byte, low5 byte, offset int) (size int, next int, err error) {
	if low5 < 29 {
		return int(low5), offset, nil
	}
	if low5 == 29 {
		if offset < 0 || offset >= len(data) {
			return 0, offset, errors.New("mmdb: truncated size (29)")
		}
		return 29 + int(data[offset]), offset + 1, nil
	}
	if low5 == 30 {
		if offset+1 >= len(data) {
			return 0, offset, errors.New("mmdb: truncated size (30)")
		}
		s := 285 + (int(data[offset])<<8 | int(data[offset+1]))
		return s, offset + 2, nil
	}
	// low5 == 31
	if offset+2 >= len(data) {
		return 0, offset, errors.New("mmdb: truncated size (31)")
	}
	s := 65821 + (int(data[offset])<<16 | int(data[offset+1])<<8 | int(data[offset+2]))
	return s, offset + 3, nil
}

// ptrTarget resolves a pointer and returns its absolute target offset within section,
// plus the offset after the pointer bytes in data.
func ptrTarget(data []byte, low5 byte, offset int) (target int, next int, err error) {
	ptrSize := int((low5 >> 3) & 0x3)
	ptrBase := int(low5 & 0x7)
	switch ptrSize {
	case 0:
		if offset < 0 || offset >= len(data) {
			return 0, offset, errors.New("mmdb: truncated pointer (0)")
		}
		return (ptrBase << 8) | int(data[offset]), offset + 1, nil
	case 1:
		if offset+1 >= len(data) {
			return 0, offset, errors.New("mmdb: truncated pointer (1)")
		}
		v := ((ptrBase << 16) | (int(data[offset]) << 8) | int(data[offset+1])) + 2048
		return v, offset + 2, nil
	case 2:
		if offset+2 >= len(data) {
			return 0, offset, errors.New("mmdb: truncated pointer (2)")
		}
		v := ((ptrBase << 24) | (int(data[offset]) << 16) | (int(data[offset+1]) << 8) | int(data[offset+2])) + 526336
		return v, offset + 3, nil
	default: // 3
		if offset+3 >= len(data) {
			return 0, offset, errors.New("mmdb: truncated pointer (3)")
		}
		v := int(binary.BigEndian.Uint32(data[offset : offset+4]))
		return v, offset + 4, nil
	}
}

// skipValue advances offset past a single encoded value without decoding it.
// Pointers are skipped by advancing past their bytes only (not followed).
func skipValue(data []byte, offset int, depth int) (int, error) {
	// Limit the bytes walked through inline collections in a single skip.
	if offset >= 0 && len(data)-offset > 65536 {
		data = data[:offset+65536]
	}
	if depth > maxMMDBDepth {
		return offset, errors.New("mmdb: skip depth limit exceeded")
	}
	typeCode, low5, offset, err := readCtrl(data, offset)
	if err != nil {
		return offset, err
	}
	if typeCode == mmdbTypePointer {
		ptrSize := int((low5 >> 3) & 0x3)
		if offset+ptrSize+1 > len(data) {
			return offset, errors.New("mmdb: truncated pointer")
		}
		return offset + ptrSize + 1, nil
	}
	size, offset, err := readSize(data, low5, offset)
	if err != nil {
		return offset, err
	}
	if size > len(data)-offset && typeCode != mmdbTypeBool {
		return offset, errors.New("mmdb: truncated value")
	}
	switch typeCode {
	case mmdbTypeString, mmdbTypeBytes:
		return offset + size, nil
	case mmdbTypeUint16, mmdbTypeUint32, mmdbTypeInt32, mmdbTypeUint64, mmdbTypeUint128:
		return offset + size, nil
	case mmdbTypeDouble:
		if size != 8 {
			return offset, errors.New("mmdb: invalid double")
		}
		return offset + 8, nil
	case mmdbTypeFloat:
		if size != 4 {
			return offset, errors.New("mmdb: invalid float")
		}
		return offset + 4, nil
	case mmdbTypeBool, mmdbTypeEnd, mmdbTypeCache:
		return offset, nil
	case mmdbTypeMap:
		for i := 0; i < size; i++ {
			offset, err = skipValue(data, offset, depth+1) // key
			if err != nil {
				return offset, err
			}
			offset, err = skipValue(data, offset, depth+1) // value
			if err != nil {
				return offset, err
			}
		}
		return offset, nil
	case mmdbTypeArray:
		for i := 0; i < size; i++ {
			offset, err = skipValue(data, offset, depth+1)
			if err != nil {
				return offset, err
			}
		}
		return offset, nil
	default:
		return offset, fmt.Errorf("mmdb: unknown type %d in skipValue", typeCode)
	}
}

// readValue follows at most one pointer. For a pointer, resume is the
// offset just past the pointer in the original stream, otherwise zero.
func readValue(data []byte, offset int) (kind, size, start, resume int, err error) {
	kind, low, next, err := readCtrl(data, offset)
	if err == nil && kind == mmdbTypePointer {
		var target int
		target, resume, err = ptrTarget(data, low, next)
		if err != nil {
			return
		}
		kind, low, next, err = readCtrl(data, target)
	}
	if err == nil {
		if kind == mmdbTypePointer {
			err = errors.New("mmdb: nested pointer")
			return
		}
		size, start, err = readSize(data, low, next)
	}
	return
}

func readString(data []byte, offset int) (string, int, error) {
	kind, size, start, resume, err := readValue(data, offset)
	if err != nil {
		return "", offset, err
	}
	if kind != mmdbTypeString || size > 4096 || size > len(data)-start {
		return "", offset, errors.New("mmdb: invalid string")
	}
	if resume == 0 {
		resume = start + size
	}
	return string(data[start : start+size]), resume, nil
}

func readUint32(data []byte, offset int) (uint32, int, error) {
	kind, size, start, resume, err := readValue(data, offset)
	if err != nil {
		return 0, offset, err
	}
	if (kind != mmdbTypeUint16 && kind != mmdbTypeUint32) || size > 4 || size > len(data)-start {
		return 0, offset, errors.New("mmdb: invalid uint")
	}
	if resume == 0 {
		resume = start + size
	}
	var v uint32
	for _, b := range data[start : start+size] {
		v = v<<8 | uint32(b)
	}
	return v, resume, nil
}
