package memory

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Evaluate accepts offline JSONL with text, expected key (empty for a negative),
// and a human-supplied real flag. Synthetic examples cannot enable promotion.
func (s *Store) Evaluate(root, path string, activate bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var tp, fp, positive, negative int
	seen := map[string]bool{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var row struct {
			Text string
			Key  *string
			Real bool
		}
		if json.Unmarshal(scanner.Bytes(), &row) != nil || row.Key == nil {
			return errors.New("invalid evaluation row")
		}
		text := strings.TrimSpace(row.Text)
		if text == "" || seen[text] {
			return errors.New("empty or duplicate example")
		}
		seen[text] = true
		if activate && !row.Real {
			return errors.New("activation requires genuine labeled examples")
		}
		key := *row.Key
		if key != "" {
			if k, _ := ruleInfo(key); k == "" {
				return errors.New("unknown label")
			}
			positive++
		} else {
			negative++
		}
		got := Local{}.Classify(text)
		if got.Key != "" && !got.Conflict {
			if got.Key == key {
				tp++
			} else {
				fp++
			}
		}
	}
	if err = scanner.Err(); err != nil {
		return err
	}
	precision := float64(tp) / float64(max(1, tp+fp))
	recall := float64(tp) / float64(max(1, positive))
	passed := positive >= 20 && negative >= 20 && precision >= .9 && recall >= .75 && fp == 0
	fmt.Printf("positive=%d negative=%d tp=%d fp=%d precision=%.1f%% recall=%.1f%% eligible=%t\n", positive, negative, tp, fp, 100*precision, 100*recall, passed && activate)
	if !activate {
		return nil
	}
	_, err = s.Exec("INSERT OR REPLACE INTO evaluations(root,version,passed) VALUES(?,?,?)", root, classifierVersion, passed)
	return err
}

func (s *Store) LearningStatus(root string) error {
	var pending, unverified int
	var gate bool
	err := s.QueryRow(`SELECT (SELECT count(*) FROM jobs WHERE root=? AND state='pending'),(SELECT count(*) FROM jobs WHERE root=? AND state='unverified'),EXISTS(SELECT 1 FROM evaluations WHERE root=? AND version=? AND passed=1)`, root, root, root, classifierVersion).Scan(&pending, &unverified, &gate)
	if err == nil {
		fmt.Printf("classifier=%s pending=%d unverified=%d auto_promote=%t\n", classifierVersion, pending, unverified, gate)
	}
	return err
}

// ExplainLearning exposes evidence identifiers, not the original prompt or tool output.
func (s *Store) ExplainLearning(id string) error {
	var key string
	if err := s.QueryRow("SELECT key FROM rules WHERE id=?", id).Scan(&key); err != nil {
		return err
	}
	problem, action := ruleInfo(key)
	if !strings.HasPrefix(key, "learned.") {
		fmt.Printf("advice: %s → %s\n", problem, action)
	}
	rows, err := s.Query(`SELECT signal,prior,evidence,coalesce(repair,0),repeated FROM observations WHERE rule=?1 OR rule IN(SELECT source FROM m62_merge WHERE target=?1) ORDER BY event`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var signal string
		var prior, proof, repair int
		var repeat bool
		if err = rows.Scan(&signal, &prior, &proof, &repair, &repeat); err != nil {
			return err
		}
		fmt.Printf("%s prior_stop=%d evidence=%d repair=%d previously_recalled=%t\n", signal, prior, proof, repair, repeat)
	}
	return rows.Err()
}
