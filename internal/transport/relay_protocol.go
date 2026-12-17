package transport

import (
	"encoding/binary"
	"errors"
)

const (
	RelayOpOpen  byte = 0x01
	RelayOpData  byte = 0x02
	RelayOpClose byte = 0x03
	RelayOpPing  byte = 0x04
	RelayOpPong  byte = 0x05

	RelayHeaderSize        = 9
	RelayMaxFrameSize      = 1 << 20
	RelayMaxFramePayload   = RelayMaxFrameSize - RelayHeaderSize
	RelayChunkSize         = 32 * 1024
	RelayDefaultMaxStreams = 64
)

var errRelayFrame = errors.New("relay: invalid frame")

func encodeRelayFrame(op byte, streamID uint64, payload []byte) []byte {
	out := make([]byte, RelayHeaderSize+len(payload))
	out[0] = op
	binary.BigEndian.PutUint64(out[1:9], streamID)
	copy(out[9:], payload)
	return out
}

func parseRelayFrame(b []byte) (op byte, streamID uint64, payload []byte, err error) {
	if len(b) < RelayHeaderSize || len(b) > RelayMaxFrameSize {
		return 0, 0, nil, errRelayFrame
	}
	op = b[0]
	streamID = binary.BigEndian.Uint64(b[1:9])
	payload = b[9:]
	switch op {
	case RelayOpOpen, RelayOpData, RelayOpClose, RelayOpPing, RelayOpPong:
	default:
		return 0, 0, nil, errRelayFrame
	}
	if op != RelayOpPing && op != RelayOpPong && streamID == 0 {
		return 0, 0, nil, errRelayFrame
	}
	if op == RelayOpOpen && len(payload) != 0 {
		return 0, 0, nil, errRelayFrame
	}
	return op, streamID, payload, nil
}
