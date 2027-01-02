package signaling

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"

	"losute/internal/direct/directory"
)

var errInvalidReply = errors.New("无效的邀请响应")

// The channel carries the HTTP status as a big-endian prefix.
const statusSize = 2

func ChannelHandler(book *directory.Book) func([]byte) []byte {
	return func(request []byte) []byte {
		status, body := respond(book, request)
		reply := make([]byte, statusSize, statusSize+len(body))
		binary.BigEndian.PutUint16(reply, uint16(status))
		return append(reply, body...)
	}
}

func ChannelReply(data []byte) (map[string]directory.Record, error) {
	if len(data) < statusSize {
		return nil, errInvalidReply
	}
	return decodeReply(int(binary.BigEndian.Uint16(data)), data[statusSize:])
}

func decodeReply(status int, body []byte) (map[string]directory.Record, error) {
	switch status {
	case http.StatusGone:
		return nil, directory.ErrExpired
	case http.StatusConflict:
		return nil, directory.ErrFull
	case http.StatusBadRequest:
		return nil, directory.ErrInvalid
	case http.StatusNotFound:
		return nil, errors.New("邀请入口返回 HTTP 404，请邀请人确认入口仍在运行，或重新生成邀请码")
	case http.StatusOK:
		if len(body) > directory.MaxSignalResponse {
			return nil, errInvalidReply
		}
		items, ok := directory.DecodeResponse(body)
		if !ok {
			return nil, errInvalidReply
		}
		return items, nil
	default:
		return nil, fmt.Errorf("邀请服务返回 %d，请检查邀请码", status)
	}
}
