package catalogsvc

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// randomHex — случайная hex-строка длиной n символов (для генерации промокодов).
func randomHex(n int) string {
	b := make([]byte, (n+1)/2)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)[:n]
}

// randomDiscount — случайная скидка в диапазоне [min, min+span) (как в триггере 009: 65..90).
func randomDiscount(min, span int) int {
	b := make([]byte, 1)
	_, _ = rand.Read(b)
	return min + int(b[0])%span
}

var _ = fmt.Sprintf
