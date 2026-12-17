package domain

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"unicode/utf8"
)

// Canonical value encoding, design D2:
//
//	value := 0x00                                   # optional field omitted
//	       | 0x01 <0|1>                             # bool
//	       | 0x02 <u32 big-endian>                  # u32
//	       | 0x03 <u64 big-endian>                  # u64 (unix ms)
//	       | 0x04 <u32 len><len bytes>              # bytes
//	       | 0x05 <u32 len><len UTF-8 bytes>        # text
//	       | 0x06 <u32 count><value>...             # list
//	       | 0x07 <u32 count>(<u16 tag><value>)...  # struct, tags ascending unique
//	signed_bytes := <u32 domain_len><ASCII domain><value(struct)>

type Kind byte

const (
	KindNone   Kind = 0x00
	KindBool   Kind = 0x01
	KindU32    Kind = 0x02
	KindU64    Kind = 0x03
	KindBytes  Kind = 0x04
	KindText   Kind = 0x05
	KindList   Kind = 0x06
	KindStruct Kind = 0x07
)

const (
	MaxBytesLen     = 1 << 20
	MaxTextLen      = 1 << 20
	MaxListLen      = 4096
	MaxStructFields = 64
	MaxDepth        = 16
	MaxEncodedSize  = 4 << 20
)

type Field struct {
	Tag   uint16
	Value Value
}

type Value struct {
	Kind   Kind
	Bool   bool
	U32    uint32
	U64    uint64
	Bytes  []byte
	Text   string
	List   []Value
	Fields []Field
}

func None() Value               { return Value{Kind: KindNone} }
func BoolValue(b bool) Value    { return Value{Kind: KindBool, Bool: b} }
func U32Value(v uint32) Value   { return Value{Kind: KindU32, U32: v} }
func U64Value(v uint64) Value   { return Value{Kind: KindU64, U64: v} }
func BytesValue(b []byte) Value { return Value{Kind: KindBytes, Bytes: b} }
func TextValue(s string) Value  { return Value{Kind: KindText, Text: s} }
func ListValue(items ...Value) Value {
	return Value{Kind: KindList, List: items}
}
func StructValue(fields ...Field) Value {
	return Value{Kind: KindStruct, Fields: fields}
}
func F(tag uint16, v Value) Field { return Field{Tag: tag, Value: v} }

type FieldSpec struct {
	Kind     Kind
	Required bool
	MaxLen   int
	MaxCount int
	ElemKind Kind
}

type StructSpec map[uint16]FieldSpec

func ValidateStruct(v Value, spec StructSpec) error {
	if v.Kind != KindStruct {
		return Err(CodeInvalidPayload)
	}
	seen := make(map[uint16]bool, len(v.Fields))
	var lastTag uint16
	for i, f := range v.Fields {
		if i > 0 && f.Tag <= lastTag {
			return Err(CodeInvalidPayload)
		}
		lastTag = f.Tag
		seen[f.Tag] = true
		fs, ok := spec[f.Tag]
		if !ok {
			return Err(CodeInvalidPayload)
		}
		if f.Value.Kind == KindNone {
			if fs.Required {
				return Err(CodeInvalidPayload)
			}
			continue
		}
		if f.Value.Kind != fs.Kind {
			return Err(CodeInvalidPayload)
		}
		switch f.Value.Kind {
		case KindBytes:
			if fs.MaxLen > 0 && len(f.Value.Bytes) > fs.MaxLen {
				return Err(CodeInvalidPayload)
			}
		case KindText:
			if fs.MaxLen > 0 && len(f.Value.Text) > fs.MaxLen {
				return Err(CodeInvalidPayload)
			}
		case KindList:
			if fs.MaxCount > 0 && len(f.Value.List) > fs.MaxCount {
				return Err(CodeInvalidPayload)
			}
			for _, item := range f.Value.List {
				if fs.ElemKind != 0 && item.Kind != fs.ElemKind {
					return Err(CodeInvalidPayload)
				}
			}
		}
	}
	for tag, fs := range spec {
		if fs.Required && !seen[tag] {
			return Err(CodeInvalidPayload)
		}
	}
	return nil
}

func Encode(v Value) ([]byte, error) {
	var buf bytes.Buffer
	if err := encodeValue(&buf, v, 0); err != nil {
		return nil, err
	}
	if buf.Len() > MaxEncodedSize {
		return nil, Err(CodeInvalidPayload)
	}
	return buf.Bytes(), nil
}

func encodeValue(buf *bytes.Buffer, v Value, depth int) error {
	if depth > MaxDepth {
		return Err(CodeInvalidPayload)
	}
	switch v.Kind {
	case KindNone:
		buf.WriteByte(byte(KindNone))
	case KindBool:
		buf.WriteByte(byte(KindBool))
		if v.Bool {
			buf.WriteByte(1)
		} else {
			buf.WriteByte(0)
		}
	case KindU32:
		buf.WriteByte(byte(KindU32))
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], v.U32)
		buf.Write(b[:])
	case KindU64:
		buf.WriteByte(byte(KindU64))
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], v.U64)
		buf.Write(b[:])
	case KindBytes:
		if len(v.Bytes) > MaxBytesLen {
			return Err(CodeInvalidPayload)
		}
		buf.WriteByte(byte(KindBytes))
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(len(v.Bytes)))
		buf.Write(b[:])
		buf.Write(v.Bytes)
	case KindText:
		if len(v.Text) > MaxTextLen || !utf8.ValidString(v.Text) {
			return Err(CodeInvalidPayload)
		}
		buf.WriteByte(byte(KindText))
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(len(v.Text)))
		buf.Write(b[:])
		buf.WriteString(v.Text)
	case KindList:
		if len(v.List) > MaxListLen {
			return Err(CodeInvalidPayload)
		}
		buf.WriteByte(byte(KindList))
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(len(v.List)))
		buf.Write(b[:])
		for _, item := range v.List {
			if err := encodeValue(buf, item, depth+1); err != nil {
				return err
			}
		}
	case KindStruct:
		if len(v.Fields) > MaxStructFields {
			return Err(CodeInvalidPayload)
		}
		// Sort tags ascending; reject duplicates.
		fields := make([]Field, len(v.Fields))
		copy(fields, v.Fields)
		for i := 1; i < len(fields); i++ {
			for j := i; j > 0 && fields[j-1].Tag > fields[j].Tag; j-- {
				fields[j-1], fields[j] = fields[j], fields[j-1]
			}
		}
		for i := 1; i < len(fields); i++ {
			if fields[i].Tag == fields[i-1].Tag {
				return Err(CodeInvalidPayload)
			}
		}
		buf.WriteByte(byte(KindStruct))
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(len(fields)))
		buf.Write(b[:])
		for _, f := range fields {
			var t [2]byte
			binary.BigEndian.PutUint16(t[:], f.Tag)
			buf.Write(t[:])
			if err := encodeValue(buf, f.Value, depth+1); err != nil {
				return err
			}
		}
	default:
		return Err(CodeInvalidPayload)
	}
	return nil
}

func Decode(data []byte) (Value, error) {
	r := &reader{data: data}
	v, err := decodeValue(r, 0)
	if err != nil {
		return Value{}, err
	}
	if r.off != len(data) {
		return Value{}, Err(CodeInvalidPayload)
	}
	return v, nil
}

type reader struct {
	data []byte
	off  int
}

func (r *reader) need(n int) error {
	if n < 0 || r.off+n > len(r.data) {
		return Err(CodeInvalidPayload)
	}
	return nil
}

func (r *reader) byte() (byte, error) {
	if err := r.need(1); err != nil {
		return 0, err
	}
	b := r.data[r.off]
	r.off++
	return b, nil
}

func (r *reader) u32() (uint32, error) {
	if err := r.need(4); err != nil {
		return 0, err
	}
	v := binary.BigEndian.Uint32(r.data[r.off : r.off+4])
	r.off += 4
	return v, nil
}

func (r *reader) u64() (uint64, error) {
	if err := r.need(8); err != nil {
		return 0, err
	}
	v := binary.BigEndian.Uint64(r.data[r.off : r.off+8])
	r.off += 8
	return v, nil
}

func decodeValue(r *reader, depth int) (Value, error) {
	if depth > MaxDepth {
		return Value{}, Err(CodeInvalidPayload)
	}
	kb, err := r.byte()
	if err != nil {
		return Value{}, err
	}
	switch Kind(kb) {
	case KindNone:
		return None(), nil
	case KindBool:
		b, err := r.byte()
		if err != nil {
			return Value{}, err
		}
		if b != 0 && b != 1 {
			return Value{}, Err(CodeInvalidPayload)
		}
		return BoolValue(b == 1), nil
	case KindU32:
		v, err := r.u32()
		if err != nil {
			return Value{}, err
		}
		return U32Value(v), nil
	case KindU64:
		v, err := r.u64()
		if err != nil {
			return Value{}, err
		}
		return U64Value(v), nil
	case KindBytes:
		n, err := r.u32()
		if err != nil {
			return Value{}, err
		}
		if n > MaxBytesLen || int(n) > len(r.data)-r.off {
			return Value{}, Err(CodeInvalidPayload)
		}
		b := append([]byte(nil), r.data[r.off:r.off+int(n)]...)
		r.off += int(n)
		return BytesValue(b), nil
	case KindText:
		n, err := r.u32()
		if err != nil {
			return Value{}, err
		}
		if n > MaxTextLen || int(n) > len(r.data)-r.off {
			return Value{}, Err(CodeInvalidPayload)
		}
		raw := r.data[r.off : r.off+int(n)]
		r.off += int(n)
		if !utf8.Valid(raw) {
			return Value{}, Err(CodeInvalidPayload)
		}
		return TextValue(string(raw)), nil
	case KindList:
		n, err := r.u32()
		if err != nil {
			return Value{}, err
		}
		if n > MaxListLen {
			return Value{}, Err(CodeInvalidPayload)
		}
		items := make([]Value, 0, n)
		for i := uint32(0); i < n; i++ {
			item, err := decodeValue(r, depth+1)
			if err != nil {
				return Value{}, err
			}
			items = append(items, item)
		}
		return ListValue(items...), nil
	case KindStruct:
		n, err := r.u32()
		if err != nil {
			return Value{}, err
		}
		if n > MaxStructFields {
			return Value{}, Err(CodeInvalidPayload)
		}
		fields := make([]Field, 0, n)
		var last uint16
		for i := uint32(0); i < n; i++ {
			if err := r.need(2); err != nil {
				return Value{}, err
			}
			tag := binary.BigEndian.Uint16(r.data[r.off : r.off+2])
			r.off += 2
			if i > 0 && tag <= last {
				return Value{}, Err(CodeInvalidPayload)
			}
			last = tag
			v, err := decodeValue(r, depth+1)
			if err != nil {
				return Value{}, err
			}
			fields = append(fields, Field{Tag: tag, Value: v})
		}
		return Value{Kind: KindStruct, Fields: fields}, nil
	default:
		return Value{}, Err(CodeInvalidPayload)
	}
}

func SignedBytes(domain string, v Value) ([]byte, error) {
	if len(domain) == 0 || len(domain) > 255 {
		return nil, Err(CodeInvalidPayload)
	}
	for i := 0; i < len(domain); i++ {
		if domain[i] < 0x20 || domain[i] > 0x7e {
			return nil, Err(CodeInvalidPayload)
		}
	}
	body, err := Encode(v)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(len(domain)))
	buf.Write(b[:])
	buf.WriteString(domain)
	buf.Write(body)
	if buf.Len() > MaxEncodedSize {
		return nil, Err(CodeInvalidPayload)
	}
	return buf.Bytes(), nil
}

func DecodeSigned(data []byte) (string, Value, error) {
	if len(data) < 4 {
		return "", Value{}, Err(CodeInvalidPayload)
	}
	n := binary.BigEndian.Uint32(data[:4])
	if n == 0 || n > 255 || int(4+n) > len(data) {
		return "", Value{}, Err(CodeInvalidPayload)
	}
	domain := string(data[4 : 4+n])
	for i := 0; i < len(domain); i++ {
		if domain[i] < 0x20 || domain[i] > 0x7e {
			return "", Value{}, Err(CodeInvalidPayload)
		}
	}
	v, err := Decode(data[4+n:])
	if err != nil {
		return "", Value{}, err
	}
	return domain, v, nil
}

// StructField returns the field with tag, or false.
func StructField(v Value, tag uint16) (Value, bool) {
	if v.Kind != KindStruct {
		return Value{}, false
	}
	for _, f := range v.Fields {
		if f.Tag == tag {
			return f.Value, true
		}
	}
	return Value{}, false
}

// MustText etc. are small helpers for decoding validated structs.
func FieldText(v Value, tag uint16) (string, error) {
	f, ok := StructField(v, tag)
	if !ok || f.Kind != KindText {
		return "", fmt.Errorf("invalid text field %d", tag)
	}
	return f.Text, nil
}
