package gemini

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PetroProg/tech-trainer/internal/models"
)

func TestValidateAndCleanDTO_AnswerSpoilersAndBlankBoundaries(t *testing.T) {
	client := NewClient("", "dummy-key", "gemini-3-flash-preview,gemini-3.5-flash-lite")

	tests := []struct {
		name        string
		category    string
		dto         models.GeneratedQuestionDTO
		wantErr     bool
		errContains string
	}{
		{
			name:     "Reject exact answer spoiler in question text (C++ std::make_unique)",
			category: "C++",
			dto: models.GeneratedQuestionDTO{
				Type:           "code_completion",
				Difficulty:     "junior",
				Question:       "Дополните код, чтобы создать уникальный указатель с помощью std::make_unique.",
				Code:           "#include <memory>\nint main() {\n    auto ptr = ___BLANK___<int>(42);\n    return 0;\n}",
				Language:       "cpp",
				Options:        []string{"std::make_unique", "std::unique_ptr", "std::make_shared", "std::shared_ptr"},
				CorrectIndices: []int{0},
				Explanation:    "std::make_unique создает unique_ptr.",
			},
			wantErr:     true,
			errContains: "answer spoiler in question text",
		},
		{
			name:     "Reject distinguishing token spoiler in question text (Rust match)",
			category: "Rust",
			dto: models.GeneratedQuestionDTO{
				Type:           "code_completion",
				Difficulty:     "junior",
				Question:       "Дополните код, чтобы сопоставить значение Option с помощью конструкции match.",
				Code:           "fn main() {\n    let x = Some(5);\n    ___BLANK___ {\n        Some(v) => println!(\"{}\", v),\n        None => {},\n    }\n}",
				Language:       "rust",
				Options:        []string{"match x", "switch x", "if x", "inspect x"},
				CorrectIndices: []int{0},
				Explanation:    "match используется для pattern matching.",
			},
			wantErr:     true,
			errContains: "distinguishing token",
		},
		{
			name:     "Allow shared command name in question when all 4 options contain it (lsof)",
			category: "DevOps & Linux",
			dto: models.GeneratedQuestionDTO{
				Type:           "code_completion",
				Difficulty:     "middle",
				Question:       "Дополните команду для вывода только PID процессов, открывших файл, через lsof.",
				Code:           "___BLANK___ /var/log/syslog",
				Language:       "bash",
				Options:        []string{"lsof -t", "lsof -i", "lsof -p", "lsof -u"},
				CorrectIndices: []int{0},
				Explanation:    "Флаг -t выводит только идентификаторы процессов.",
			},
			wantErr: false,
		},
		{
			name:     "Reject duplicate token immediately after ___BLANK___ (SQL SELECT SELECT)",
			category: "SQL",
			dto: models.GeneratedQuestionDTO{
				Type:           "code_completion",
				Difficulty:     "middle",
				Question:       "Дополните SQL-запрос с использованием CTE, чтобы получить все строки из временной выборки.",
				Code:           "WITH active_users AS (\n    SELECT id, name FROM users WHERE status = 'active'\n)\n___BLANK___ SELECT * FROM active_users;",
				Language:       "sql",
				Options:        []string{"AS", "FROM", "WHERE", "SELECT"},
				CorrectIndices: []int{3},
				Explanation:    "После CTE следует основной запрос SELECT.",
			},
			wantErr:     true,
			errContains: "blank boundary",
		},
		{
			name:     "Reject duplicate token immediately before ___BLANK___ (Python [x ___BLANK___)",
			category: "Python",
			dto: models.GeneratedQuestionDTO{
				Type:           "code_completion",
				Difficulty:     "junior",
				Question:       "Дополните выражение, чтобы получить список только с четными числами.",
				Code:           "numbers = [1, 2, 3, 4]\nevens = [x ___BLANK___ for x in numbers if x % 2 == 0]",
				Language:       "python",
				Options:        []string{"* 2", "x", "+ 2", "** 2"},
				CorrectIndices: []int{1},
				Explanation:    "Перед for указывается элемент x.",
			},
			wantErr:     true,
			errContains: "blank boundary",
		},
		{
			name:     "Reject overlapping boundary token (Cisco ip route 0.0.0.0 0.0.0.0 + 0.0.0.0)",
			category: "Cisco Networking",
			dto: models.GeneratedQuestionDTO{
				Type:           "code_completion",
				Difficulty:     "middle",
				Question:       "Дополните команду настройки статического маршрута по умолчанию в Cisco IOS.",
				Code:           "Router(config)# ___BLANK___ 0.0.0.0 192.168.1.1",
				Language:       "text",
				Options:        []string{"ip route 0.0.0.0", "router ospf 0.0.0.0", "ip default-gateway", "ip route 0.0.0.0 0.0.0.0"},
				CorrectIndices: []int{3},
				Explanation:    "Маршрут по умолчанию требует 0.0.0.0 0.0.0.0.",
			},
			wantErr:     true,
			errContains: "blank boundary",
		},
		{
			name:     "Accept clean code_completion without spoilers or boundary overlaps",
			category: "C++",
			dto: models.GeneratedQuestionDTO{
				Type:           "code_completion",
				Difficulty:     "junior",
				Question:       "Дополните код, чтобы безопасно создать умный указатель с единоличным владением объектом.",
				Code:           "#include <memory>\nint main() {\n    auto ptr = ___BLANK___<int>(42);\n    return 0;\n}",
				Language:       "cpp",
				Options:        []string{"std::make_unique", "std::unique_ptr", "std::make_shared", "std::shared_ptr"},
				CorrectIndices: []int{0},
				Explanation:    "Функция std::make_unique создает умный указатель std::unique_ptr.",
			},
			wantErr: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dtoCopy := tc.dto
			err := client.validateAndCleanDTO(&dtoCopy, tc.category, "")
			if tc.wantErr && err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.errContains)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}
			if tc.wantErr && tc.errContains != "" && !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.errContains)) {
				t.Fatalf("expected error containing %q, got: %v", tc.errContains, err)
			}
		})
	}
}

func TestModelCascadeFallbackOn503(t *testing.T) {
	calledModels := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "gemini-3-flash-preview") {
			calledModels = append(calledModels, "gemini-3-flash-preview")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":503,"message":"High demand"}}`))
			return
		}
		if strings.Contains(r.URL.Path, "gemini-3.5-flash-lite") {
			calledModels = append(calledModels, "gemini-3.5-flash-lite")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"candidates": [{
					"content": {
						"parts": [{
							"text": "{\"type\":\"code_completion\",\"difficulty\":\"junior\",\"question\":\"Вставьте пропущенный метод для добавления элемента в конец вектора.\",\"code\":\"fn main() {\\n    let mut v = vec![1, 2];\\n    v.___BLANK___;\\n}\",\"language\":\"rust\",\"options\":[\"push(3)\",\"append(3)\",\"add(3)\",\"put(3)\"],\"correct_indices\":[0],\"explanation\":\"Метод push добавляет элемент в конец вектора.\"}"
						}]
					}
				}]
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "test-key", "gemini-3-flash-preview,gemini-3.5-flash-lite")
	dto, err := client.GenerateQuestion(context.Background(), "Rust", "Rust vectors", "junior")
	if err != nil {
		t.Fatalf("expected fallback to succeed, got error: %v", err)
	}
	if dto.Options[0] != "push(3)" {
		t.Fatalf("unexpected option[0]: %q", dto.Options[0])
	}
	if len(calledModels) != 2 || calledModels[0] != "gemini-3-flash-preview" || calledModels[1] != "gemini-3.5-flash-lite" {
		t.Fatalf("unexpected model call order: %v", calledModels)
	}
}
