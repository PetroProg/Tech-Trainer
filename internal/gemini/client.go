package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/PetroProg/tech-trainer/internal/models"
)

var (
	prefixRegex      = regexp.MustCompile(`^(?i)(?:option\s*|вариант\s*)?[A-DА-Г1-4][\.\)\:\-]\s*`)
	dummyOptionRegex = regexp.MustCompile(`^(?i)(?:option|вариант)\s+[a-dа-г0-9]$`)
	ciscoCidrRegex   = regexp.MustCompile(`(?i)ip\s+address\s+[0-9\.]+\s*/\d+`)
	fenceRegex       = regexp.MustCompile("(?s)```([a-zA-Z0-9_\\-#+]*)\\n?(.*?)\\n?```")
	choiceHintRegex  = regexp.MustCompile(`(?i)\s*\((?:choose|select|выберите)\s*(?:one|two|three|four|один|два|три|[1-4])\)\s*`)
	altBlankRegex    = regexp.MustCompile(`(?:\{\{\s*BLANK\s*\}\}|\[\s*BLANK\s*\]|<\s*BLANK\s*>|/\*\s*___+\s*\*/|___+)`)
)

// Client handles communication with Google Gemini Generative Language REST API.
type Client struct {
	baseURL    string
	apiKey     string
	modelName  string
	httpClient *http.Client
}

// NewClient creates a new Google Gemini API client.
func NewClient(baseURL, apiKey, modelName string) *Client {
	cleanBaseURL := strings.TrimRight(baseURL, "/")
	if cleanBaseURL == "" {
		cleanBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	}
	cleanModel := strings.TrimSpace(modelName)
	if cleanModel == "" {
		cleanModel = "gemini-3.5-flash-lite"
	}
	cleanModel = strings.TrimPrefix(cleanModel, "models/")

	return &Client{
		baseURL:   cleanBaseURL,
		apiKey:    strings.TrimSpace(apiKey),
		modelName: cleanModel,
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

// GetModelName returns the configured model identifier.
func (c *Client) GetModelName() string {
	return c.modelName
}

// UnloadModel is a no-op for cloud-hosted Gemini.
func (c *Client) UnloadModel(ctx context.Context) error {
	return nil
}

// Ping checks if the Gemini API is reachable with the configured API key and model.
func (c *Client) Ping(ctx context.Context) bool {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	url := fmt.Sprintf("%s/models/%s?key=%s", c.baseURL, c.modelName, c.apiKey)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()

	return resp.StatusCode == http.StatusOK
}

type geminiPart struct {
	Text string `json:"text"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiGenerationConfig struct {
	ResponseMimeType string  `json:"responseMimeType"`
	Temperature      float64 `json:"temperature"`
}

type geminiRequest struct {
	Contents         []geminiContent        `json:"contents"`
	GenerationConfig geminiGenerationConfig `json:"generationConfig"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
			Role string `json:"role"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
		Index        int    `json:"index"`
	} `json:"candidates"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error,omitempty"`
}

// GenerateQuestion requests a structured technical question from Google Gemini API with strict validation.
func (c *Client) GenerateQuestion(ctx context.Context, categoryName, promptInstructions, difficulty string) (*models.GeneratedQuestionDTO, error) {
	diffLevel := strings.ToLower(strings.TrimSpace(difficulty))
	if diffLevel != "middle" {
		diffLevel = "junior"
	}

	systemPrompt := `Ты — ведущий разработчик и автор интерактивных технических тренажеров по программированию, сетям и инфраструктуре (по аналогии с Duolingo / Mimo для инженеров).
Твоя задача — сгенерировать ровно 1 практическое, лаконичное и технически безупречное задание в формате JSON.

ГЛАВНЫЕ ПРАВИЛА ЯЗЫКА И СТИЛЯ:
1. ЯЗЫК:
   - Поля "question" и "explanation" пиши СТРОГО НА РУССКОМ ЯЗЫКЕ!
   - Формулировки должны быть короткими, живыми и понятными с первого взгляда (1 короткое предложение в "question").
   - Все технические термины (slice, goroutine, mutex, ownership, borrow, VLAN, trunk, OSPF, Dockerfile, multi-stage, B-Tree, регистр RAX и т.д.), команды и сам код оставляй в оригинале.
2. ЗАПРЕТ НА «СТЕНЫ ТЕКСТА»:
   - КАТЕГОРИЧЕСКИ ЗАПРЕЩЕНЫ задачи вида «Найдите потенциальные проблемы в коде» с длинными текстовыми абзацами в вариантах ответа!
   - Каждый вариант в "options" должен быть КОРОТКИМ (от 2 до 75 символов): это либо фрагмент кода/команды для вставки, либо конкретный результат вывода, либо короткий термин/команда.

3. ФОРМАТЫ ЗАДАНИЙ (строго следуй запрошенному формату):
   А) "type": "code_completion" (ВСТАВКА БЛОКА В КОД — основной интерактивный формат):
      - В поле "code" напиши наглядный фрагмент кода или конфигурации (3–8 строк), в котором РОВНО ОДНО ключевое выражение, инструкция, команда, флаг, метод или регистр заменены на точный маркер: ___BLANK___
      - В "question" напиши короткое задание на русском: например, "Вставьте пропущенный блок кода, чтобы..." или "Дополните команду, чтобы...".
      - В "options" помести 4 коротких варианта кода/команды, которые пользователь может вставить на место ___BLANK___.
      - В "correct_indices" должен быть СТРОГО 1 правильный индекс (например, [0]).
   Б) "type": "code_analysis" (ЧТО ВЫВЕДЕТ КОД):
      - В поле "code" помести короткий завершенный фрагмент кода (3–8 строк) без пропусков.
      - В "question" спроси: "Что выведет этот код при выполнении?" или "Какое значение вернет функция / окажется в регистре?".
      - В "options" дай 4 конкретных варианта вывода или значения.
      - В "correct_indices" — строго 1 правильный индекс.
   В) "type": "multiple_choice" (КОРОТКИЙ ПРАКТИЧЕСКИЙ ВОПРОС):
      - Поля "code": "" и "language": "" должны быть пустыми.
      - В "question" задай конкретный практический вопрос (например, "Какая команда..." или "Какой флаг...").
      - В "options" — 4 коротких варианта (команды или краткие фразы до 80 символов).

4. ТЕХНИЧЕСКАЯ ТОЧНОСТЬ:
   - Дважды проверяй математику, фильтрацию, индексы и логику операторов (в Bash && выполняется при успехе 0, а || при ошибке!).
   - Cisco IOS: маски IPv4 на интерфейсах строго в десятичном виде (255.255.255.0), никогда не используй /CIDR в команде ip address.
   - DevOps & Linux: только Bash, Linux CLI, systemd, Dockerfile, сети. Никогда не пиши код на Go/Java/C# в категории DevOps.
   - В "options" НИКОГДА не пиши префиксы ("A. ", "1. ") и не оборачивай варианты в тройные бэктики.

СТРОГИЙ ФОРМАТ JSON (БЕЗ ЛИШНИХ КЛЮЧЕЙ):
{
  "type": "code_completion",
  "difficulty": "junior",
  "question": "Вставьте пропущенный блок кода, чтобы...",
  "code": "fn main() {\n    let mut v = vec![1, 2, 3];\n    v.___BLANK___;\n    println!(\"{:?}\", v);\n}",
  "language": "rust",
  "options": [
    "push(4)",
    "append(4)",
    "add(4)",
    "insert(4)"
  ],
  "correct_indices": [0],
  "explanation": "Краткое и понятное объяснение на русском языке (2-3 предложения): почему правильный блок работает и почему остальные не подходят."
}`

	userPrompt := fmt.Sprintf("Категория: %s\nИнструкции темы: %s\nЦелевой уровень сложности: %s\n\nСгенерируй 1 качественное практическое задание строго в формате JSON на русском языке.",
		categoryName, promptInstructions, diffLevel)

	reqBody := geminiRequest{
		Contents: []geminiContent{
			{
				Parts: []geminiPart{
					{Text: systemPrompt + "\n\n" + userPrompt},
				},
			},
		},
		GenerationConfig: geminiGenerationConfig{
			ResponseMimeType: "application/json",
			Temperature:      0.35,
		},
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal gemini request: %w", err)
	}

	url := fmt.Sprintf("%s/models/%s:generateContent?key=%s", c.baseURL, c.modelName, c.apiKey)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(jsonData))
	if err != nil {
		return nil, fmt.Errorf("failed to create gemini request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("gemini api call failed: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read gemini response body: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gemini api returned status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var geminiResp geminiResponse
	if err := json.Unmarshal(bodyBytes, &geminiResp); err != nil {
		return nil, fmt.Errorf("failed to decode gemini response wrapper: %w", err)
	}

	if geminiResp.Error != nil {
		return nil, fmt.Errorf("gemini error: %s (code %d)", geminiResp.Error.Message, geminiResp.Error.Code)
	}

	if len(geminiResp.Candidates) == 0 || len(geminiResp.Candidates[0].Content.Parts) == 0 {
		return nil, fmt.Errorf("gemini returned no content candidates")
	}

	rawJSON := geminiResp.Candidates[0].Content.Parts[0].Text
	rawJSON = strings.TrimSpace(rawJSON)

	if strings.HasPrefix(rawJSON, "```") {
		firstNewline := strings.Index(rawJSON, "\n")
		if firstNewline != -1 {
			rawJSON = rawJSON[firstNewline+1:]
		}
		if idx := strings.LastIndex(rawJSON, "```"); idx != -1 {
			rawJSON = rawJSON[:idx]
		}
		rawJSON = strings.TrimSpace(rawJSON)
	}

	var dto models.GeneratedQuestionDTO
	if err := json.Unmarshal([]byte(rawJSON), &dto); err != nil {
		return nil, fmt.Errorf("failed to unmarshal question JSON: %w (raw: %s)", err, rawJSON)
	}

	dto.Difficulty = diffLevel

	if err := c.validateAndCleanDTO(&dto, categoryName, promptInstructions); err != nil {
		return nil, fmt.Errorf("validation error: %w", err)
	}

	return &dto, nil
}

// validateAndCleanDTO ensures the generated question meets all correctness, formatting, and safety standards.
func (c *Client) validateAndCleanDTO(dto *models.GeneratedQuestionDTO, categoryName, promptInstructions string) error {
	if len(dto.Options) != 4 {
		return fmt.Errorf("invalid options count: expected 4, got %d", len(dto.Options))
	}

	// 1. Strip redundant option prefixes, strip markdown fences, reject placeholders and overly long essays
	seen := make(map[string]bool)
	for i, opt := range dto.Options {
		trimmed := strings.TrimSpace(opt)
		if dummyOptionRegex.MatchString(trimmed) {
			return fmt.Errorf("placeholder dummy option detected: %q", trimmed)
		}

		cleaned := prefixRegex.ReplaceAllString(trimmed, "")
		cleaned = strings.TrimSpace(cleaned)

		if strings.HasPrefix(cleaned, "```") {
			lines := strings.Split(cleaned, "\n")
			if len(lines) >= 2 && strings.HasPrefix(lines[0], "```") && strings.HasSuffix(lines[len(lines)-1], "```") {
				cleaned = strings.TrimSpace(strings.Join(lines[1:len(lines)-1], "\n"))
			}
		}

		if cleaned == "" || dummyOptionRegex.MatchString(cleaned) {
			return fmt.Errorf("option %d is empty or placeholder (%q)", i, opt)
		}
		if len([]rune(cleaned)) > 160 {
			return fmt.Errorf("option %d is too verbose (%d chars), max allowed is 160 chars", i, len([]rune(cleaned)))
		}
		normKey := strings.Join(strings.Fields(cleaned), " ")
		if seen[normKey] {
			return fmt.Errorf("duplicate option detected: %q", cleaned)
		}
		seen[normKey] = true
		dto.Options[i] = cleaned
	}

	// 2. Validate CorrectIndices
	if len(dto.CorrectIndices) < 1 || len(dto.CorrectIndices) > 2 {
		return fmt.Errorf("invalid correct_indices count: expected 1 or 2, got %d", len(dto.CorrectIndices))
	}

	correctSet := make(map[int]bool)
	for _, idx := range dto.CorrectIndices {
		if idx < 0 || idx >= 4 {
			return fmt.Errorf("correct_index %d out of bounds [0..3]", idx)
		}
		if correctSet[idx] {
			return fmt.Errorf("duplicate index %d in correct_indices", idx)
		}
		correctSet[idx] = true
	}

	// 3. Cisco Anti-Hallucination
	isCisco := strings.Contains(strings.ToLower(categoryName), "cisco") ||
		strings.Contains(strings.ToLower(categoryName), "network") ||
		strings.Contains(strings.ToLower(promptInstructions), "cisco")
	if isCisco {
		for i, opt := range dto.Options {
			if correctSet[i] && ciscoCidrRegex.MatchString(opt) {
				return fmt.Errorf("cisco hallucination: /CIDR mask in ip address on interface: %q", opt)
			}
			if correctSet[i] && strings.Contains(strings.ToLower(opt), "config-if") && strings.Contains(strings.ToLower(opt), "ip default-gateway") {
				return fmt.Errorf("cisco hallucination: ip default-gateway in config-if: %q", opt)
			}
		}
	}

	// 4. Extract any code fence from question text if model accidentally placed code in prompt
	if match := fenceRegex.FindStringSubmatch(dto.Question); len(match) > 2 {
		fenceLang := strings.TrimSpace(match[1])
		fenceCode := strings.TrimSpace(match[2])
		dto.Question = strings.TrimSpace(fenceRegex.ReplaceAllString(dto.Question, ""))
		if strings.TrimSpace(dto.Code) == "" || strings.TrimSpace(dto.Code) == fenceCode {
			dto.Code = fenceCode
			if dto.Language == "" && fenceLang != "" {
				dto.Language = fenceLang
			}
		}
	}

	// 5. Clean code fences and normalize ___BLANK___ markers
	cleanCode := strings.TrimSpace(dto.Code)
	if strings.HasPrefix(cleanCode, "```") {
		lines := strings.Split(cleanCode, "\n")
		if len(lines) >= 2 && strings.HasPrefix(lines[0], "```") && strings.HasSuffix(lines[len(lines)-1], "```") {
			cleanCode = strings.TrimSpace(strings.Join(lines[1:len(lines)-1], "\n"))
		}
	}
	if !strings.Contains(cleanCode, "___BLANK___") && altBlankRegex.MatchString(cleanCode) {
		cleanCode = altBlankRegex.ReplaceAllString(cleanCode, "___BLANK___")
	}
	dto.Code = cleanCode

	hasBlank := strings.Contains(dto.Code, "___BLANK___")
	if dto.Type == "code_completion" && !hasBlank {
		return fmt.Errorf("type is code_completion, but code does not contain ___BLANK___ marker")
	}
	if hasBlank {
		dto.Type = "code_completion"
		if len(dto.CorrectIndices) != 1 {
			return fmt.Errorf("code_completion questions must have exactly 1 correct option, got %d", len(dto.CorrectIndices))
		}
	}


	// 6. Syntax completeness and domain guards for code snippets
	if len(dto.Code) > 0 {
		codeToCheck := dto.Code
		if hasBlank && len(dto.CorrectIndices) == 1 {
			codeToCheck = strings.ReplaceAll(dto.Code, "___BLANK___", dto.Options[dto.CorrectIndices[0]])
		}

		if strings.Count(codeToCheck, "(") != strings.Count(codeToCheck, ")") {
			return fmt.Errorf("code snippet has unbalanced parentheses")
		}
		if strings.Count(codeToCheck, "{") != strings.Count(codeToCheck, "}") {
			return fmt.Errorf("code snippet has unbalanced curly braces")
		}

		lines := strings.Split(codeToCheck, "\n")
		if len(lines) > 0 {
			lastLine := strings.TrimSpace(lines[len(lines)-1])
			if !strings.HasPrefix(lastLine, "//") && !strings.HasPrefix(lastLine, "#") && !strings.HasPrefix(lastLine, ";") {
				quoteCount := 0
				for j := 0; j < len(lastLine); j++ {
					if lastLine[j] == 34 && (j == 0 || lastLine[j-1] != 92) {
						quoteCount++
					}
				}
				if quoteCount%2 != 0 {
					return fmt.Errorf("code snippet appears truncated with unclosed quote on final line: %q", lastLine)
				}
			}
		}

		isInfra := strings.Contains(strings.ToLower(categoryName), "devops") ||
			strings.Contains(strings.ToLower(categoryName), "linux") ||
			strings.Contains(strings.ToLower(categoryName), "docker") ||
			strings.Contains(strings.ToLower(categoryName), "container")

		if isInfra {
			lowerLang := strings.ToLower(dto.Language)
			lowerCode := strings.ToLower(dto.Code)
			if lowerLang == "go" || lowerLang == "golang" || lowerLang == "java" || lowerLang == "csharp" || lowerLang == "cpp" ||
				strings.Contains(lowerCode, "package main") || strings.Contains(lowerCode, "func main()") {
				return fmt.Errorf("infra category (%s) must not contain application programming code (%s)", categoryName, lowerLang)
			}
		}

		if !hasBlank {
			dto.Type = "code_analysis"
		}
	} else {
		dto.Type = "multiple_choice"
		dto.Language = ""
	}

	// 7. Choice hints cleanup (Russian)
	dto.Question = strings.TrimSpace(choiceHintRegex.ReplaceAllString(dto.Question, " "))
	if len(dto.CorrectIndices) == 2 {
		dto.Question += " (Выберите два)"
	}

	// 8. Anti-spoiler guard ONLY for non-blank questions
	if len(dto.Code) > 0 && !hasBlank {
		normCode := strings.Join(strings.Fields(dto.Code), " ")
		for _, opt := range dto.Options {
			normOpt := strings.Join(strings.Fields(opt), " ")
			if normCode == normOpt || dto.Code == opt {
				dto.Code = ""
				dto.Language = ""
				dto.Type = "multiple_choice"
				break
			}
		}
	}

	return nil
}
