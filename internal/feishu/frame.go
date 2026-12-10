package feishu

import (
	"encoding/binary"
	"errors"
	"strconv"
)

// Frame is one long-connection WebSocket message: the protobuf message pbbp2.Frame
// of the Feishu SDK. Field numbers and encoding follow that SDK.
type Frame struct {
	SeqID           uint64
	LogID           uint64
	Service         int32
	Method          int32
	Headers         []Header
	PayloadEncoding string
	PayloadType     string
	Payload         []byte
	LogIDNew        string
}

type Header struct{ Key, Value string }

const (
	methodControl = 0
	methodData    = 1
	maxFrame      = 1 << 20
)

var errFrame = errors.New("invalid Feishu frame")

func (f Frame) header(key string) string {
	for _, h := range f.Headers {
		if h.Key == key {
			return h.Value
		}
	}
	return ""
}

func (f Frame) intHeader(key string) int {
	n, err := strconv.Atoi(f.header(key))
	if err != nil {
		return 0
	}
	return n
}

func appendVarint(b []byte, field int, v uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(b, uint64(field)<<3), v)
}

func appendBytes(b []byte, field int, v []byte) []byte {
	b = binary.AppendUvarint(b, uint64(field)<<3|2)
	return append(binary.AppendUvarint(b, uint64(len(v))), v...)
}

// Marshal writes the fields in the SDK's order. Required and string fields are always
// present; the payload only when it is set.
func (f Frame) Marshal() []byte {
	b := appendVarint(nil, 1, f.SeqID)
	b = appendVarint(b, 2, f.LogID)
	b = appendVarint(b, 3, uint64(int64(f.Service)))
	b = appendVarint(b, 4, uint64(int64(f.Method)))
	for _, h := range f.Headers {
		inner := appendBytes(appendBytes(nil, 1, []byte(h.Key)), 2, []byte(h.Value))
		b = appendBytes(b, 5, inner)
	}
	b = appendBytes(b, 6, []byte(f.PayloadEncoding))
	b = appendBytes(b, 7, []byte(f.PayloadType))
	if f.Payload != nil {
		b = appendBytes(b, 8, f.Payload)
	}
	return appendBytes(b, 9, []byte(f.LogIDNew))
}

// fields walks one protobuf message, calling fn for each varint or length-delimited field
// and skipping 32- and 64-bit fields.
func fields(b []byte, fn func(field int, varint uint64, data []byte) error) error {
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 || key>>3 == 0 || key>>3 > 1<<29 {
			return errFrame
		}
		b = b[n:]
		field := int(key >> 3)
		switch key & 7 {
		case 0:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return errFrame
			}
			b = b[n:]
			if err := fn(field, v, nil); err != nil {
				return err
			}
		case 1:
			if len(b) < 8 {
				return errFrame
			}
			b = b[8:]
		case 2:
			size, n := binary.Uvarint(b)
			if n <= 0 || size > uint64(len(b)-n) {
				return errFrame
			}
			data := b[n : n+int(size)]
			b = b[n+int(size):]
			if err := fn(field, 0, data); err != nil {
				return err
			}
		case 5:
			if len(b) < 4 {
				return errFrame
			}
			b = b[4:]
		default:
			return errFrame
		}
	}
	return nil
}

// UnmarshalFrame decodes a frame of at most 1 MiB. The four required fields must be present.
func UnmarshalFrame(b []byte) (Frame, error) {
	var f Frame
	if len(b) > maxFrame {
		return f, errFrame
	}
	seen := 0
	err := fields(b, func(field int, v uint64, data []byte) error {
		varint := data == nil
		switch field {
		case 1, 2, 3, 4:
			if !varint {
				return errFrame
			}
			seen |= 1 << field
			switch field {
			case 1:
				f.SeqID = v
			case 2:
				f.LogID = v
			case 3:
				f.Service = int32(int64(v))
			case 4:
				f.Method = int32(int64(v))
			}
		case 5:
			if varint {
				return errFrame
			}
			var h Header
			hs := 0
			if err := fields(data, func(field int, _ uint64, value []byte) error {
				if field != 1 && field != 2 {
					return nil
				}
				if value == nil {
					return errFrame
				}
				hs |= field
				if field == 1 {
					h.Key = string(value)
				} else {
					h.Value = string(value)
				}
				return nil
			}); err != nil || hs != 3 {
				return errFrame
			}
			f.Headers = append(f.Headers, h)
		case 6, 7, 8, 9:
			if varint {
				return errFrame
			}
			switch field {
			case 6:
				f.PayloadEncoding = string(data)
			case 7:
				f.PayloadType = string(data)
			case 8:
				f.Payload = append([]byte{}, data...)
			case 9:
				f.LogIDNew = string(data)
			}
		}
		return nil
	})
	if err == nil && seen != 0b11110 {
		err = errFrame
	}
	if err != nil {
		return Frame{}, err
	}
	return f, nil
}
