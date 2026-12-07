package db

import (
	"fmt"
	"path/filepath"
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
			Options:        []string{"correct_ans", "wrong_1", "wrong_2", "wrong_3"},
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
		if text != "correct_ans" {
			t.Fatalf("expected correct option text 'correct_ans', got %q", text)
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
