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
// complete lines of a Claude Code transcript, and the byte offset after
// the last complete line. Bookmark stores that count as order and that
// offset as the cursor, and does not emit the historical blocks. A last
// line with no newline stays unread. A line the reader cannot parse is
// skipped. A complete line longer than maxTranscriptLine is skipped so
// later complete lines stay readable.
func countClaudeThinking(path string, stop <-chan struct{}) (int, int64, error) {
	return claudeThinkingBefore(path, -1, stop)
}

// claudeOrderBefore is the number of non-empty thinking blocks in complete
// lines that end at or before offset. A cursor saved before thinking was
// counted can still have order 0; the next live block uses this count.
// A complete line longer than maxTranscriptLine is skipped so the count
// still includes thinking on later complete lines.
func claudeOrderBefore(path string, offset int64, stop <-chan struct{}) (int, error) {
	order, _, err := claudeThinkingBefore(path, offset, stop)
	return order, err
}

// claudeThinkingBefore counts non-empty thinking blocks in complete lines.
// limit < 0 reads through the last complete line. limit >= 0 stops at
// limit and does not count a line that crosses it. The returned offset is
// the first unread byte of that scan. A complete line longer than
// maxTranscriptLine is skipped.
func claudeThinkingBefore(path string, limit int64, stop <-chan struct{}) (int, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	var pending []byte
	order := 0
	var offset int64
	for {
		if stopped(stop) {
			return order, offset, errStop
		}
		if limit >= 0 && offset >= limit {
			return order, offset, nil
		}
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			pending = append(pending, chunk...)
		}
		if len(pending) > maxTranscriptLine {
			already := int64(len(pending))
			complete := pending[len(pending)-1] == '\n'
			pending = nil
			var skipped int64
			if !complete {
				var skipErr error
				skipped, complete, skipErr = discardUntilNewline(br, stop)
				if skipErr != nil {
					return order, offset, skipErr
				}
			}
			if !complete {
				return order, offset, nil
			}
			next := offset + already + skipped
			if limit >= 0 && next > limit {
				return order, offset, nil
			}
			offset = next
			continue
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			return order, offset, nil
		}
		if err != nil {
			return order, offset, err
		}
		line := pending
		pending = nil
		next := offset + int64(len(line))
		if limit >= 0 && next > limit {
			return order, offset, nil
		}
		offset = next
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
