// Package appsign 为 Pixiu httpcall 客户端的出站请求生成 AppID / AppSecret 签名。
package appsign

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/bpcoder16/baize/service/appauth/internal/appsigv1"
	"github.com/bpcoder16/pixiu/cryptox"
	"github.com/bpcoder16/pixiu/infra/httpcall"
	"github.com/go-resty/resty/v2"
)

// Option 在初始化时校验凭证，为配置了 OptBaseURL 或 OptCluster 的客户端启用签名。
// 请将其放在其他选项之后。签名独占 Resty 的 PreRequestHook，Host 校验和重定向策略由 Pixiu 统一管理。
func Option(appID, appSecret string) (httpcall.Option, error) {
	mac, err := appsigv1.NewMAC(appID, appSecret)
	if err != nil {
		return nil, err
	}
	configure := httpcall.OptResty(func(c *resty.Client) {
		// 此时 Resty 已完成选址和正文序列化，每次切换节点都会重新签名。
		c.SetPreRequestHook(func(_ *resty.Client, req *http.Request) error {
			return signRequest(req, appID, mac)
		})
	})
	requireTarget := httpcall.OptRequireConfiguredTarget()
	return func(c *httpcall.Client) {
		requireTarget(c)
		configure(c)
	}, nil
}

func signRequest(req *http.Request, appID string, mac *cryptox.HMACSHA256) error {
	if req.Method == http.MethodConnect {
		return errors.New("appsign: CONNECT tunnels use an authority target")
	}

	// 从 Resty 已序列化的正文副本流式计算摘要，保留待发送正文的读取位置。
	bodyHash := sha256.New()
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return errors.New("appsign: request body cannot be replayed for signing")
		}
		body, err := req.GetBody()
		if err != nil {
			return err
		}
		defer func() { _ = body.Close() }()
		if _, err = io.Copy(bodyHash, body); err != nil {
			return err
		}
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	nonce := hex.EncodeToString(random[:])
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	signature, err := mac.Sign(appsigv1.Message(appID, timestamp, nonce, req.Method, req.URL.RequestURI(), bodyHash.Sum(nil)))
	if err != nil {
		return err
	}
	req.Header.Set(appsigv1.AppIDHeader, appID)
	req.Header.Set(appsigv1.TimestampHeader, timestamp)
	req.Header.Set(appsigv1.NonceHeader, nonce)
	req.Header.Set(appsigv1.SignatureHeader, hex.EncodeToString(signature))
	return nil
}
