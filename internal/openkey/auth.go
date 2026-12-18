package openkey

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"time"
	"unicode/utf8"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
)

var lowerSignature = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *Service) Authenticate(r *http.Request, body []byte) (Key, error) {
	for _, name := range []string{"X-Access-Key", "X-Timestamp", "X-Nonce", "X-Signature"} {
		if len(r.Header.Values(name)) != 1 {
			return Key{}, ErrClient
		}
	}
	if !lowerSignature.MatchString(r.Header.Get("X-Signature")) || r.URL.ForceQuery || r.URL.RawQuery != "" {
		return Key{}, ErrClient
	}
	sig, err := accesskey.Parse(r.Header, time.Now())
	if err != nil {
		return Key{}, ErrClient
	}
	k, err := s.Active(r.Context(), sig.Key)
	if err != nil {
		return Key{}, err
	}
	secret, err := s.box.Open(k.secret)
	if err != nil {
		return Key{}, err
	}
	if !sig.Verify(r, body, secret) {
		return Key{}, ErrClient
	}
	fresh, err := s.nonces.ClaimNonce(r.Context(), sig.Key+":"+sig.Nonce, accesskey.NonceTTL)
	if err != nil {
		return Key{}, err
	}
	if !fresh {
		return Key{}, ErrClient
	}
	k.secret = ""
	return k, nil
}

// ReadBody caps all OA JSON inputs and keeps the exact bytes for signing.
func ReadBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	return io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
}

// DecodeObject rejects duplicate or unknown fields so the signed contract is unambiguous.
func DecodeObject(body []byte, dst any, fields ...string) error {
	if !utf8.Valid(body) {
		return ErrConfig
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return ErrConfig
	}
	allowed := make(map[string]bool, len(fields))
	for _, key := range fields {
		allowed[key] = true
	}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || !allowed[key] {
			return ErrConfig
		}
		delete(allowed, key)
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return ErrConfig
		}
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return ErrConfig
	}
	return nil
}
