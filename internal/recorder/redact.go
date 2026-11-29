package recorder

import (
	"regexp"
	"strings"
)

var rtspURLPattern = regexp.MustCompile(`(?i)rtsps?://[^\s'"<>]+`)

// redactRTSP substitui URLs RTSP (incluindo credenciais e host/IP) por um marcador seguro
// antes de registrar saída de FFmpeg ou mensagens de erro em logs.
func redactRTSP(s, rawURL string) string {
	redacted := rtspURLPattern.ReplaceAllString(s, "rtsp://[REDACTED]")
	if rawURL != "" {
		redacted = strings.ReplaceAll(redacted, rawURL, "rtsp://[REDACTED]")
	}
	return redacted
}
