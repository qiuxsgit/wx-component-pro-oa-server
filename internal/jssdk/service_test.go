package jssdk

import "testing"

func TestSignOfficialVector(t *testing.T) {
	const ticket = "sM4AOVdWfPE4DxkXGEs8VMCPGGVi4C3VM0P37wVUCFvkVAy_90u5h9nbSlYy3-Sl-HhTdfl2fzFy1AOcHKP7qg"
	const page = "http://mp.weixin.qq.com?params=value"
	if got := signature(ticket, "Wm3WZYTPz0wzccnW", 1414587457, page); got != "0f9de62fce790f9a083d5c99e95740ceb90c27ed" {
		t.Fatalf("official signature = %q", got)
	}
	if signature(ticket, "nonce", 1, "https://example.com/?a=%2f&b=2") == signature(ticket, "nonce", 1, "https://example.com/?b=2&a=%2F") {
		t.Fatal("original encoding and query order were lost")
	}
}
