package appauth

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bpcoder16/baize/httpauth"
	"github.com/bpcoder16/baize/service/appauth/internal/appsigv1"
	"github.com/redis/go-redis/v9"
)

func TestSignatureTimeWindow(t *testing.T) {
	const now int64 = 1_700_000_000
	for _, tc := range []struct {
		offset int64
		fresh  bool
	}{
		{-121, false},
		{-120, true},
		{120, true},
		{121, false},
	} {
		creds := credentials{timestamp: now + tc.offset}
		if got := creds.fresh(now); got != tc.fresh {
			t.Errorf("时间偏差 %+d 秒：fresh = %t，预期 %t", tc.offset, got, tc.fresh)
		}
	}
}

func TestConfiguration(t *testing.T) {
	db := redis.NewClient(&redis.Options{MaxRetries: -1})
	defer db.Close()
	file := filepath.Join(t.TempDir(), "baize.appauth.yaml")
	key := strings.Repeat("ab", 32)
	row := "  - {appID: demo, appSecret: \"" + key + "\", permissions: [users.read]}\n"
	for name, content := range map[string]string{
		"duplicate AppID":   "clients:\n" + row + row,
		"empty appSecret":   "clients:\n" + strings.Replace(row, key, "", 1),
		"missing appSecret": "clients:\n" + strings.Replace(row, "appSecret: \""+key+"\", ", "", 1),
		"invalid AppID":     "clients:\n" + strings.ReplaceAll(row, "demo", "bad id"),
		"unknown field":     "clients:\n" + row + "extra: true\n",
		"negative limit":    "maxBodyBytes: -1\nclients:\n" + row,
		"blank permission":  "clients:\n" + strings.ReplaceAll(row, "users.read", "''"),
		"invalid hex":       "clients:\n" + strings.Replace(row, key, strings.Repeat("zz", 32), 1),
		"legacy secretEnv":  "clients:\n" + strings.Replace(row, "appSecret:", "secretEnv:", 1),
	} {
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(file, "profiles", db); err == nil || active.Load() != nil {
			t.Fatalf("%s：错误配置已发布", name)
		}
	}
	if err := os.WriteFile(file, []byte("clients: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, retries := range []int{0, 1} {
		retryingDB := redis.NewClient(&redis.Options{MaxRetries: retries})
		_, err := Load(file, "profiles", retryingDB)
		_ = retryingDB.Close()
		if err == nil || active.Load() != nil {
			t.Fatalf("maxRetries=%d 时应拒绝装配验证器", retries)
		}
	}
	disable, err := Load(file, "profiles", db)
	if err != nil {
		t.Fatalf("停用全部调用方：%v", err)
	}
	disable()
	if err := os.WriteFile(file, []byte("maxBodyBytes: 2\nclients:\n"+row), 0600); err != nil {
		t.Fatal(err)
	}
	release, err := Load(file, "profiles", db)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	r := httptest.NewRequest("POST", "/users", strings.NewReader("abc"))
	r.ContentLength = -1 // 分块发送的超长正文同样受限。
	ts := time.Now().Unix()
	r.Header.Set("X-App-Id", "demo")
	r.Header.Set("X-Timestamp", strconv.FormatInt(ts, 10))
	r.Header.Set("X-Nonce", strings.Repeat("0", 32))
	r.Header.Set("X-Signature", strings.Repeat("0", 64))
	if _, err := active.Load().verify(r, "users.read", ts); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("超长请求结果 %v", err)
	}
}

func signedRequest(t testing.TB, body string) (*verifier, *http.Request) {
	t.Helper()
	mac, err := appsigv1.NewMAC("demo", strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	v := &verifier{clients: map[string]client{"demo": {mac: mac, permissions: map[string]bool{"read": true}}}, maxBodyBytes: defaultMaxBodyBytes}
	r := httptest.NewRequest("POST", "/path?q=1", strings.NewReader(body))
	const nonce = "abcdef0123456789abcdef0123456789"
	hash := sha256.Sum256([]byte(body))
	sig, err := mac.Sign([]byte("demo\n1700000000\n" + nonce + "\nPOST\n/path?q=1\n" + hex.EncodeToString(hash[:])))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("X-App-Id", "demo")
	r.Header.Set("X-Timestamp", "1700000000")
	r.Header.Set("X-Nonce", nonce)
	r.Header.Set("X-Signature", hex.EncodeToString(sig))
	return v, r
}

func TestVerifyBodyAndHeaders(t *testing.T) {
	body := strings.Repeat("x", 1024)
	for _, length := range []int64{-1, 0, 8, 1024} {
		v, r := signedRequest(t, body)
		r.ContentLength = length
		if _, err := v.verify(r, "read", 1700000000); err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r.Body)
		if err != nil || string(got) != body {
			t.Fatalf("长度 %d，恢复正文错误 %v", length, err)
		}
	}
	v, r := signedRequest(t, body)
	r.ContentLength = 8
	v.maxBodyBytes = 1023
	if _, err := v.verify(r, "read", 1700000000); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("正文限制被绕过 %v", err)
	}
	for _, name := range []string{"X-App-Id", "X-Timestamp", "X-Nonce", "X-Signature"} {
		v, r := signedRequest(t, body)
		r.Header.Add(name, r.Header.Get(name))
		if _, err := v.verify(r, "read", 1700000000); !errors.Is(err, httpauth.ErrInvalidCredentials) {
			t.Fatalf("重复 %s 头 %v", name, err)
		}
	}
	for _, name := range []string{"X-Nonce", "X-Signature"} {
		v, r := signedRequest(t, body)
		r.Header.Set(name, strings.ToUpper(r.Header.Get(name)))
		if _, err := v.verify(r, "read", 1700000000); !errors.Is(err, httpauth.ErrInvalidCredentials) {
			t.Fatalf("大写 %s 头 %v", name, err)
		}
	}
}

func TestVerifyPreallocatedBodyLimit(t *testing.T) {
	// 声明长度命中预分配分支，仍须按实际读取的字节数检查上限并恢复正文。
	for _, limit := range []int{512, 513, 1024, 64 << 10} {
		for _, size := range []int{limit - 1, limit, limit + 1} {
			body := strings.Repeat("x", size)
			v, r := signedRequest(t, body)
			v.maxBodyBytes = int64(limit)
			r.ContentLength = int64(limit)
			_, err := v.verify(r, "read", 1700000000)
			if size > limit {
				if !errors.Is(err, ErrBodyTooLarge) {
					t.Fatalf("上限 %d，实际 %d，应拒绝超限正文，得到 %v", limit, size, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("上限 %d，实际 %d，验签失败 %v", limit, size, err)
			}
			if got, err := io.ReadAll(r.Body); err != nil || string(got) != body {
				t.Fatalf("上限 %d，实际 %d，恢复正文失败 %v", limit, size, err)
			}
		}
	}
}

func BenchmarkVerify(b *testing.B) {
	for _, size := range []int{0, 128, 16384} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			body := strings.Repeat("x", size)
			v, r := signedRequest(b, body)
			b.ReportAllocs()
			for b.Loop() {
				r.Body = http.NoBody
				if size != 0 {
					r.Body = io.NopCloser(strings.NewReader(body))
				}
				if _, err := v.verify(r, "read", 1700000000); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
