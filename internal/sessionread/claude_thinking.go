package sessionread

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/record"
)

// thinkingFrom returns the non-empty thinking blocks on one Claude Code
// assistant record. signature is not copied. Order is the block's place
// among non-empty thinking blocks already seen in that file.
func thinkingFrom(path string, rec map[string]any, session sessionOf, lineOff int64, order *int) []Reasoning {
	if rec["type"] != "assistant" {
		return nil
	}
	msg, _ := rec["message"].(map[string]any)
	if msg == nil {
		return nil
	}
	content, _ := msg["content"].([]any)
	if len(content) == 0 {
		return nil
	}
	sid := session(path, rec)
	var out []Reasoning
	for i, item := range content {
		block, ok := item.(map[string]any)
		if !ok || block["type"] != "thinking" {
			continue
		}
		text, _ := block["thinking"].(string)
		if strings.TrimSpace(text) == "" {
			continue
		}
		out = append(out, Reasoning{
			SessionID: sid,
			Order:     *order,
			Text:      record.KeepReasoning(text),
			EventID:   claudeThinkingEventID(sid, path, lineOff, i),
		})
		*order++
	}
	return out
}

func claudeThinkingEventID(session, path string, lineOff int64, index int) string {
	sum := sha256.Sum256([]byte(session + "\x00" + path + "\x00" + strconv.FormatInt(lineOff, 10) + "\x00" + strconv.Itoa(index)))
	return hex.EncodeToString(sum[:])
}

// countClaudeThinking is the number of non-empty thinking blocks in
// complete lines of a Claude Code transcript. Bookmark stores that count
// as order and does not emit the historical blocks. A line the reader
// cannot parse is skipped.
func countClaudeThinking(path string, stop <-chan struct{}) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	var pending []byte
	order := 0
	for {
		if stopped(stop) {
			return order, nil
		}
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			pending = append(pending, chunk...)
		}
		if len(pending) > maxTranscriptLine {
			return order, bufio.ErrTooLong
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			return order, nil
		}
		if err != nil {
			return order, err
		}
		line := pending
		pending = nil
		text := strings.TrimSpace(string(line))
		if text == "" {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(text), &rec) != nil {
			continue
		}
		n := 0
		thinkingFrom(path, rec, claudeSession, 0, &n)
		order += n
	}
}
