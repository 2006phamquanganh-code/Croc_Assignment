package codephrase

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// StreamComponents keeps the advertised rendezvous ID separate from the secret.
type StreamComponents struct {
	RoomName       string
	PAKEPassphrase string
}

func GenerateStream() (string, error) { return generateWords(rand.Reader, 6) }

func ParseStream(code string) (StreamComponents, error) {
	words, ok := effWordSequence(strings.TrimSpace(code), 6)
	if !ok {
		return StreamComponents{}, fmt.Errorf("invalid stream invitation: expected six EFF words")
	}
	digest := sha256.Sum256([]byte(strings.Join(words[:2], "-") + "croc-stream-v1"))
	return StreamComponents{hex.EncodeToString(digest[:]), strings.Join(words[2:], "-")}, nil
}
