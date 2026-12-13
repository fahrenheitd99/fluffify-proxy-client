package parser

import (
	"encoding/base64"
	"testing"
)

func b64(t *testing.T, s string) string {
	t.Helper()
	return base64.RawStdEncoding.EncodeToString([]byte(s))
}

func TestTransportStack(t *testing.T) {
	cases := []struct {
		name string
		link string
		want string
	}{
		{"vless reality xhttp", "vless://u@h:443?type=xhttp&security=reality&pbk=k#N", "vless/xhttp/reality"},
		{"vless без параметров", "vless://u@h:443#N", "vless/tcp/none"},
		{"vmess ws tls", "vmess://" + b64(t, `{"add":"h","port":443,"id":"i","net":"ws","tls":"tls"}`), "vmess/ws/tls"},
		{"hysteria2", "hysteria2://p@h:443#N", "hysteria2/hysteria/tls"},
		{"trojan grpc", "trojan://p@h:443?type=grpc&serviceName=svc#N", "trojan/grpc/tls"},
		{"shadowsocks", "ss://" + b64(t, "aes-256-gcm:pass") + "@h:443#N", "shadowsocks/tcp/none"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n, err := ParseURI(tc.link)
			if err != nil {
				t.Fatalf("ParseURI: %v", err)
			}
			if got := n.TransportStack(); got != tc.want {
				t.Fatalf("TransportStack() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTransportStackParts(t *testing.T) {
	if got := TransportStack("", "", ""); got != "none/none/none" {
		t.Fatalf("пустые части = %q", got)
	}
	if got := TransportStack(" VLESS ", " XHTTP ", " reality "); got != "vless/xhttp/reality" {
		t.Fatalf("нормализация = %q", got)
	}
}
