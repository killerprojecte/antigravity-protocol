package wire

import (
	"crypto/rand"
	"fmt"
	"hash/fnv"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ProtocolCompatibility identifies the audited native wire baseline. It is
// not the gateway's product version and must not be presented as the official
// Antigravity CLI build identity.
const ProtocolCompatibility = "1.5.30-core-inference"

// HashSessionID hashes the raw UTF-8 conversation ID, before normalization.
func HashSessionID(conversationID string) string {
	if conversationID == "" {
		return ""
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(conversationID))
	return strconv.FormatInt(int64(h.Sum64()), 10)
}

func uuid() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("operating system random source unavailable")
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func acceptsUUID(s string) bool {
	if len(s) == 45 {
		if !strings.EqualFold(s[:9], "urn:uuid:") {
			return false
		}
		s = s[9:]
	} else if len(s) == 38 {
		s = s[1:37]
	}
	if len(s) != 32 && len(s) != 36 {
		return false
	}
	for i, c := range []byte(s) {
		if len(s) == 36 && (i == 8 || i == 13 || i == 18 || i == 23) {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'F') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func normalizeConversationID(s string) string {
	if i := strings.LastIndexByte(s, '/'); i >= 0 && acceptsUUID(s[i+1:]) {
		return s[i+1:]
	}
	return s
}

func ComputeRequestID(requestType, conversationID, trajectoryID string, step int32, at time.Time) string {
	if requestType == "" {
		requestType = "unknown"
	}
	if trajectoryID == "" {
		return requestType + "/" + uuid()
	}
	parts := []string{requestType}
	if conversationID != "" {
		parts = append(parts, normalizeConversationID(conversationID))
	}
	parts = append(parts, strconv.FormatInt(at.UnixMilli(), 10), trajectoryID, strconv.FormatInt(int64(step), 10))
	return strings.Join(parts, "/")
}

func gatewayUserAgent(track string) string {
	method := "consumer"
	if track == "gcp" {
		method = "gcp"
	}
	// Identify this gateway honestly. The protocol compatibility baseline is
	// metadata; it is not an official CLI version or build CL.
	return "antigravity-protocol/dev (protocol=" + ProtocolCompatibility + "; os_type=" + runtime.GOOS + "; arch=" + runtime.GOARCH + "; auth_method=" + method + ")"
}
