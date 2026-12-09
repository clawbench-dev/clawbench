package confirm

import (
	"bytes"
	"errors"
	"io"
	"net/http"
)

// maxPeekBody 是「为了生成描述而预先读请求体」的上限。超过它的请求体不读，
// 只当没有描述信息——删除、发邮件、改配置都不会有这么大的合法请求体。
const maxPeekBody = 1 << 20

// errBodyTooLarge 表示请求体超过上限，调用方按「没有描述信息」处理。
var errBodyTooLarge = errors.New("confirm: 请求体过大，跳过读取")

// readAndRestoreBody 读一遍请求体，读完把同样的字节放回去，后续 handler
// 照常能解码。
//
// http.Request.Body 只能读一次，而中间件要在 handler 之前看内容生成描述，
// 所以必须换一个新的 reader 放回去。
func readAndRestoreBody(r *http.Request) ([]byte, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	limited := io.LimitReader(r.Body, maxPeekBody+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		// 读失败时已经消费掉一部分，放回能放回的部分，别让 handler 卡死。
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return nil, err
	}
	if len(raw) > maxPeekBody {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return nil, errBodyTooLarge
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return raw, nil
}
