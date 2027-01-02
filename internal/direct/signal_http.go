package direct

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"losute/internal/direct/directory"
	"losute/internal/direct/signaling"
)

var errExpired = errors.New("成员租期已过，重新注册")

func (i Invitation) exchange(ctx context.Context, rec directory.Record) (map[string]directory.Record, error) {
	if i.provider.Public() {
		return i.remote(ctx, rec)
	}
	res, err := signaling.Post(ctx, i.base, i.provider, i.token, directory.EncodeRequest(rec))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict {
		return nil, fmt.Errorf("网络已满，最多 %d 人", maxMembers)
	}
	if res.StatusCode == http.StatusGone {
		return nil, errExpired
	}
	if res.StatusCode == http.StatusNotFound {
		return nil, errors.New("邀请入口返回 HTTP 404，请邀请人确认入口仍在运行，或重新生成邀请码")
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("邀请服务返回 %d，请检查邀请码", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, directory.MaxSignalResponse+1))
	if err != nil || len(body) > directory.MaxSignalResponse {
		return nil, errors.New("无效的邀请响应")
	}
	items, ok := directory.DecodeResponse(body)
	if !ok {
		return nil, errors.New("无效的邀请响应")
	}
	return items, nil
}
