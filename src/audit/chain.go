package audit

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const zeroHash = "0000000000000000000000000000000000000000000000000000000000000000"

type chainIssue struct {
	line   int
	reason string
}

func hashLine(line []byte) string {
	sum := sha256.Sum256(line)
	return hex.EncodeToString(sum[:])
}

func (w *Writer) ensureChainLocked() {
	if w.initialized {
		return
	}
	if w.prevHash == "" {
		w.prevHash = zeroHash
	}
	last, issue, alreadyReported, err := inspectChain(filepath.Join(w.cfg.Dir, w.cfg.Filename), filepath.Join(w.cfg.Dir, "audit.anchor"))
	if err != nil {
		log.Printf("audit: chain verification unavailable: %v", err)
		w.initialized = true
		return
	}
	if last != "" {
		w.prevHash = last
	}
	w.initialized = true
	if issue != nil && !alreadyReported {
		w.reportChainIssueLocked(issue)
	}
}

func (w *Writer) reportChainIssueLocked(issue *chainIssue) {
	details := map[string]any{"file": w.cfg.Filename, "reason": issue.reason}
	if issue.line > 0 {
		details["line"] = issue.line
	}
	w.appendLocked(Entry{
		Event: "security.audit_chain_broken", Category: "security", Severity: SeverityCritical,
		Actor: Actor{Type: "system"}, Details: details, Result: ResultFailure,
	}, true)
}

func inspectChain(logPath, anchorPath string) (lastHash string, issue *chainIssue, alreadyReported bool, err error) {
	anchor, anchorErr := os.ReadFile(anchorPath)
	anchorExists := anchorErr == nil
	if anchorErr != nil && !errors.Is(anchorErr, os.ErrNotExist) {
		return "", nil, false, anchorErr
	}
	if anchorExists {
		anchor = []byte(strings.TrimSpace(string(anchor)))
		if len(anchor) != 64 {
			issue = &chainIssue{reason: "anchor_mismatch"}
			anchor = []byte(zeroHash)
		}
		if _, decodeErr := hex.DecodeString(string(anchor)); decodeErr != nil {
			issue = &chainIssue{reason: "anchor_mismatch"}
			anchor = []byte(zeroHash)
		}
	} else {
		anchor = []byte(zeroHash)
	}

	f, openErr := os.Open(logPath)
	if errors.Is(openErr, os.ErrNotExist) {
		if anchorExists {
			return string(anchor), issue, false, nil
		}
		return zeroHash, issue, false, nil
	}
	if openErr != nil {
		return "", nil, false, openErr
	}
	defer func() { _ = f.Close() }()

	reader := bufio.NewReaderSize(f, 64<<10)
	expected := string(anchor)
	reportedForIssue := false
	lineNumber := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			lineNumber++
			content := strings.TrimSuffix(string(line), "\n")
			content = strings.TrimSuffix(content, "\r")
			var entry Entry
			decodeErr := json.Unmarshal([]byte(content), &entry)
			badReason := ""
			switch {
			case decodeErr != nil:
				badReason = "chain_mismatch"
			case entry.Prev == "":
				if !anchorExists && lineNumber == 1 {
					badReason = "anchor_missing"
				} else {
					badReason = "chain_mismatch"
				}
			case lineNumber == 1 && entry.Prev != expected:
				if anchorExists {
					badReason = "anchor_mismatch"
				} else {
					badReason = "anchor_missing"
				}
			case lineNumber > 1 && entry.Prev != expected:
				badReason = "chain_mismatch"
			}
			if badReason != "" && issue == nil {
				issue = &chainIssue{line: lineNumber, reason: badReason}
			}
			if issue != nil && entry.Event == "security.audit_chain_broken" && matchesIssue(entry, logPath, issue) {
				reportedForIssue = true
			}
			expected = hashLine([]byte(content))
			lastHash = expected
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return lastHash, issue, reportedForIssue, readErr
		}
	}
	if lineNumber == 0 {
		lastHash = expected
	}
	return lastHash, issue, reportedForIssue, nil
}

func matchesIssue(entry Entry, logPath string, issue *chainIssue) bool {
	file, _ := entry.Details["file"].(string)
	reason, _ := entry.Details["reason"].(string)
	line, _ := entry.Details["line"].(float64)
	return file == filepath.Base(logPath) && reason == issue.reason && (issue.line == 0 || int(line) == issue.line)
}

func writeAnchor(dir, hash string) error {
	if hash == "" {
		hash = zeroHash
	}
	path := filepath.Join(dir, "audit.anchor")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(hash+"\n"), 0o600); err != nil {
		return fmt.Errorf("write audit anchor: %w", err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("secure audit anchor: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace audit anchor: %w", err)
	}
	return nil
}
