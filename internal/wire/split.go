package wire

import (
	"encoding/base64"
	"fmt"
)

// Chunk size derivation (design.md §3.3, must stay in sync):
//
//	API Gateway per-message payload limit 131072 B
//	API Gateway single-frame limit         32768 B
//	base64 expansion                       4/3
//	Frame JSON fixed overhead              ≈110 B (t/sid/mid/seq/last/b + 32B sid + 32B mid)
//	reserve                                FrameOverheadBudget = 256 B
//
//	ChunkBytes = 90000
//	  → base64(90000) = 120000 B
//	  → 120000 + 256  = 120256 B  <  131072 B    margin ≈8%
//
// A chunk larger than the 32 KB single-frame limit is written as WebSocket
// continuation frames by wss.writeMessage, so the per-frame limit never
// triggers either. Larger chunks cut the message count ~5.5× versus 16 KiB.

// Split cuts ciphertext into a sequence of data frames; it errors when the
// message would exceed MaxChunksPerMsg chunks.
func Split(sid, msgID string, ciphertext []byte) ([]Frame, error) {
	if len(ciphertext) == 0 {
		return nil, fmt.Errorf("wire: split: empty ciphertext")
	}
	n := (len(ciphertext) + ChunkBytes - 1) / ChunkBytes
	if n > MaxChunksPerMsg {
		return nil, fmt.Errorf("wire: split: %d chunks exceeds MaxChunksPerMsg %d", n, MaxChunksPerMsg)
	}
	frames := make([]Frame, 0, n)
	for i := 0; i < n; i++ {
		lo := i * ChunkBytes
		hi := lo + ChunkBytes
		if hi > len(ciphertext) {
			hi = len(ciphertext)
		}
		frames = append(frames, Frame{
			T:     TypeData,
			Sid:   sid,
			MsgID: msgID,
			Seq:   i,
			Last:  i == n-1,
			Body:  base64.StdEncoding.EncodeToString(ciphertext[lo:hi]),
		})
	}
	return frames, nil
}
