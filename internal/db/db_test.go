package db

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PetroProg/tech-trainer/internal/models"
)

func TestSaveGeneratedQuestionShufflesOptions(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer database.Close()

	catID, err := database.CreateCategory(models.Category{
		Slug:               "docker-test",
		Name:               "Docker Test",
		Description:        "Test",
		PromptInstructions: "Test",
		IsActive:           true,
	})
	if err != nil {
		t.Fatalf("CreateCategory failed: %v", err)
	}

	const total = 40
	posCounts := make(map[int]int)

	for i := 0; i < total; i++ {
		dto := models.GeneratedQuestionDTO{
			Type:           "multiple_choice",
			Difficulty:     "middle",
			Question:       fmt.Sprintf("Question %d?", i),
			Options:        []string{fmt.Sprintf("correct_ans_%d", i), "wrong_1", "wrong_2", "wrong_3"},
			CorrectIndices: []int{0},
			Explanation:    "Because correct_ans is right.",
		}
		saved, err := database.SaveGeneratedQuestion(dto, catID)
		if err != nil || !saved {
			t.Fatalf("SaveGeneratedQuestion(%d) failed: saved=%v err=%v", i, saved, err)
		}
	}

	rows, err := database.conn.Query(`SELECT option_text, is_correct, order_idx FROM options WHERE is_correct = 1`)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var text string
		var isCorrect, orderIdx int
		if err := rows.Scan(&text, &isCorrect, &orderIdx); err != nil {
			t.Fatalf("scan failed: %v", err)
		}
		if !strings.HasPrefix(text, "correct_ans_") {
			t.Fatalf("expected correct option text prefix 'correct_ans_', got %q", text)
		}
		posCounts[orderIdx]++
		count++
	}
	if count != total {
		t.Fatalf("expected %d correct options, got %d", total, count)
	}
	if len(posCounts) < 2 {
		t.Fatalf("expected shuffled positions across multiple indices, got %v", posCounts)
	}
}


func TestNearDuplicateRejectionAndRecentSummaries(t *testing.T) {
	database, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer database.Close()

	cat, err := database.GetCategoryBySlug("devops-linux")
	if err != nil || cat == nil {
		t.Fatalf("failed to get devops-linux category: %v", err)
	}

	q1 := models.GeneratedQuestionDTO{
		Type:           "code_analysis",
		Difficulty:     "middle",
		Question:       "Что выведет этот Bash-скрипт при выполнении?",
		Code:           "#!/bin/bash\nset -e\nfalse\necho \"Hello\"",
		Language:       "bash",
		Options:        []string{"Завершение с ошибкой без вывода", "Hello", "false", "0"},
		CorrectIndices: []int{0},
		Explanation:    "set -e прерывает выполнение при ненулевом коде возврата.",
	}
	saved, err := database.SaveGeneratedQuestion(q1, cat.ID)
	if err != nil || !saved {
		t.Fatalf("expected first question to save, got saved=%v err=%v", saved, err)
	}

	// Cosmetic clone with changed string literal and slightly different question text
	q1Clone := models.GeneratedQuestionDTO{
		Type:           "code_analysis",
		Difficulty:     "middle",
		Question:       "Что выведет этот Bash-скрипт при выполнении в терминале?",
		Code:           "#!/bin/bash\nset -e\nfalse\necho \"Hello, World!\"",
		Language:       "bash",
		Options:        []string{"Ничего не выведет", "Hello, World!", "false", "1"},
		CorrectIndices: []int{0},
		Explanation:    "set -e останавливает скрипт на false.",
	}
	saved, err = database.SaveGeneratedQuestion(q1Clone, cat.ID)
	if err != nil {
		t.Fatalf("unexpected err on clone: %v", err)
	}
	if saved {
		t.Fatalf("expected cosmetic clone of set -e script to be rejected as near-duplicate")
	}

	// Distinct completion questions sharing a template but testing different commands must BOTH be allowed
	qMask := models.GeneratedQuestionDTO{
		Type:           "code_completion",
		Difficulty:     "middle",
		Question:       "Дополните команду systemctl, чтобы полностью заблокировать запуск службы.",
		Code:           "sudo systemctl ___BLANK___ nginx.service",
		Language:       "bash",
		Options:        []string{"mask", "stop", "disable", "kill"},
		CorrectIndices: []int{0},
		Explanation:    "mask создает симлинк на /dev/null.",
	}
	qEnable := models.GeneratedQuestionDTO{
		Type:           "code_completion",
		Difficulty:     "middle",
		Question:       "Дополните команду systemctl, чтобы включить автозапуск службы при загрузке.",
		Code:           "sudo systemctl ___BLANK___ nginx.service",
		Language:       "bash",
		Options:        []string{"enable", "start", "reload", "mask"},
		CorrectIndices: []int{0},
		Explanation:    "enable добавляет юнит в автозагрузку.",
	}
	if s, err := database.SaveGeneratedQuestion(qMask, cat.ID); err != nil || !s {
		t.Fatalf("expected qMask to save, got saved=%v err=%v", s, err)
	}
	if s, err := database.SaveGeneratedQuestion(qEnable, cat.ID); err != nil || !s {
		t.Fatalf("expected qEnable to save (different answer), got saved=%v err=%v", s, err)
	}

	// Recent summaries should include code snippet and correct answer
	recent, err := database.GetRecentQuestionTitles(cat.ID, 10)
	if err != nil || len(recent) != 3 {
		t.Fatalf("expected 3 recent summaries, got %d err=%v", len(recent), err)
	}
	foundCodeHint := false
	for _, entry := range recent {
		if strings.Contains(entry, "set -e") && strings.Contains(entry, "ответ:") {
			foundCodeHint = true
			break
		}
	}
	if !foundCodeHint {
		t.Fatalf("expected recent summary to include code and answer, got: %v", recent)
	}
}
