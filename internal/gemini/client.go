package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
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
	altBlankRegex    = regexp.MustCompile(`(?i)(?:\{\{\s*BLANK\s*\}\}|\[\s*BLANK\s*\]|<\s*BLANK\s*>|/\*\s*___+\s*\*/|___+[a-z0-9_-]*___+|___+)`)
	identTokenRegex  = regexp.MustCompile(`[a-zA-Z_][a-zA-Z0-9_:-]{2,}`)
	pureNumberRegex  = regexp.MustCompile(`^-?\d+(?:\.\d+)?$`)
)

// Client handles communication with Google Gemini Generative Language REST API with automatic model fallback.
type Client struct {
	baseURL    string
	apiKey     string
	modelName  string
	modelNames []string
	httpClient *http.Client
}

// NewClient creates a new Google Gemini API client supporting a comma-separated fallback chain of models.
func NewClient(baseURL, apiKey, modelName string) *Client {
	cleanBaseURL := strings.TrimRight(baseURL, "/")
	if cleanBaseURL == "" {
		cleanBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	}

	var modelsList []string
	for _, raw := range strings.Split(modelName, ",") {
		m := strings.TrimSpace(raw)
		m = strings.TrimPrefix(m, "models/")
		if m != "" {
			modelsList = append(modelsList, m)
		}
	}
	if len(modelsList) == 0 {
		modelsList = []string{"gemini-3-flash-preview", "gemini-3.5-flash-lite"}
	}

	return &Client{
		baseURL:    cleanBaseURL,
		apiKey:     strings.TrimSpace(apiKey),
		modelName:  modelsList[0],
		modelNames: modelsList,
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

// GetModelName returns the primary configured model identifier (or cascade summary).
func (c *Client) GetModelName() string {
	if len(c.modelNames) > 1 {
		return strings.Join(c.modelNames, " -> ")
	}
	return c.modelName
}

// UnloadModel is a no-op for cloud-hosted Gemini.
func (c *Client) UnloadModel(ctx context.Context) error {
	return nil
}

// Ping checks if the Gemini API is reachable with at least one configured model in the fallback chain.
func (c *Client) Ping(ctx context.Context) bool {
	for _, m := range c.modelNames {
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		url := fmt.Sprintf("%s/models/%s?key=%s", c.baseURL, m, c.apiKey)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
		if err != nil {
			cancel()
			continue
		}
		resp, err := c.httpClient.Do(req)
		cancel()
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return true
		}
	}
	return false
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
      - В "question" напиши короткое задание на русском, описывающее ЦЕЛЬ или РЕЗУЛЬТАТ действия: например, "Вставьте пропущенный блок кода, чтобы..." или "Дополните команду, чтобы...".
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

4. КРИТИЧЕСКИЕ ПРАВИЛА ПРОТИВ СПОЙЛЕРОВ И ДУБЛИКАТОВ:
   - ЗАПРЕТ СПОЙЛЕРОВ В ВОПРОСЕ ("question"):
     КАТЕГОРИЧЕСКИ ЗАПРЕЩЕНО называть в поле "question" саму функцию, метод, ключевое слово, инструкцию, команду или условие, которые являются правильным ответом!
     * ПЛОХО (спойлер): "Дополните код, чтобы создать указатель с помощью std::make_unique." (когда ответ: "std::make_unique")
     * ХОРОШО: "Дополните код, чтобы безопасно создать умный указатель с единоличным владением объектом."
     * ПЛОХО (спойлер): "Дополните запрос, чтобы выбрать неудаленные записи (deleted_at IS NULL)." (когда ответ: "WHERE deleted_at IS NULL")
     * ХОРОШО: "Дополните SQL-запрос условием фильтрации до группировки, чтобы учитывать только записи с пустым полем deleted_at."
   - ЗАПРЕТ ДУБЛИРОВАНИЯ ТОКЕНОВ ВОКРУГ ___BLANK___ В ПОЛЕ "code":
     Перед возвратом JSON мысленно подставь правильный вариант из "options" на место ___BLANK___ в "code". В получившемся коде НЕ ДОЛЖНО быть задвоенных ключевых слов, переменных или аргументов!
     * ПЛОХО (дубликат в коде): "___BLANK___ SELECT * FROM active_users;" при ответе "SELECT" (дает "SELECT SELECT").
     * ПЛОХО (дубликат в коде): "evens = [x ___BLANK___ for x in nums]" при ответе "x" (дает "[x x for ...]").
     * ПЛОХО (дубликат аргумента): "Router(config)# ___BLANK___ 0.0.0.0 192.168.1.1" при ответе "ip route 0.0.0.0 0.0.0.0".
     * ХОРОШО: Вырезай в ___BLANK___ весь логический токен или блок целиком, не оставляя его части слева или справа от маркера.
   - ОДНОЗНАЧНОСТЬ ДИСТРАКТОРОВ:
     Все 3 неправильных варианта в "options" должны быть синтаксически или логически НЕВЕРНЫМИ для данной задачи. Не добавляй в дистракторы альтернативный рабочий синтаксис (например, нельзя ставить одновременно "except KeyError:" и "except KeyError as e:").
   - РАЗНООБРАЗИЕ ПОДТЕМ И ЗАПРЕТ ШАБЛОННЫХ КЛОНОВ:
     Всегда выбирай подтему и команду из инструкций категории, которых НЕТ в списке уже существующих вопросов. КАТЕГОРИЧЕСКИ ЗАПРЕЩЕНО делать косметические вариации одного и того же скрипта (например, менять "Hello" на "Hello, World!" или "Step 1" в одном и том же примере с set -e / false / echo).

5. ТЕХНИЧЕСКАЯ ТОЧНОСТЬ:
   - Дважды проверяй математику, фильтрацию, индексы и логику операторов (в Bash && выполняется при успехе 0, а || при ошибке!).
   - Cisco IOS: маски IPv4 на интерфейсах строго в десятичном виде (255.255.255.0), никогда не используй /CIDR в команде ip address.
   - DevOps & Linux: только Bash, Linux CLI, systemd, Dockerfile, сети. Никогда не пиши код на Go/Java/C# в категории DevOps.
   - В "options" НИКОГДА не пиши префиксы ("A. ", "1. ") и не оборачивай варианты в тройные бэктики.

СТРОГИЙ ФОРМАТ JSON (БЕЗ ЛИШНИХ КЛЮЧЕЙ):
{
  "type": "code_completion",
  "difficulty": "junior",
  "question": "Вставьте пропущенный вызов метода, чтобы добавить число 4 в конец вектора.",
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
			Temperature:      0.65,
		},
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal gemini request: %w", err)
	}

	bodyBytes, err := c.callWithModelFallback(ctx, jsonData)
	if err != nil {
		return nil, err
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

// callWithModelFallback executes the generateContent request across the configured model chain,
// falling back to the next model on 404, 429, 5xx, or timeout/network errors.
func (c *Client) callWithModelFallback(ctx context.Context, jsonData []byte) ([]byte, error) {
	var lastErr error
	for i, model := range c.modelNames {
		url := fmt.Sprintf("%s/models/%s:generateContent?key=%s", c.baseURL, model, c.apiKey)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(jsonData))
		if err != nil {
			return nil, fmt.Errorf("failed to create gemini request: %w", err)
		}
		httpReq.Header.Set("Content-Type", "application/json")

		resp, err := c.httpClient.Do(httpReq)
		if err != nil {
			lastErr = fmt.Errorf("gemini api call (%s) failed: %w", model, err)
			if i+1 < len(c.modelNames) && ctx.Err() == nil {
				log.Printf("[Gemini] Model %s network/timeout error (%v), falling back to %s", model, err, c.modelNames[i+1])
				continue
			}
			return nil, lastErr
		}

		bodyBytes, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("failed to read gemini response body (%s): %w", model, readErr)
			if i+1 < len(c.modelNames) && ctx.Err() == nil {
				continue
			}
			return nil, lastErr
		}

		if resp.StatusCode == http.StatusOK {
			return bodyBytes, nil
		}

		lastErr = fmt.Errorf("gemini api (%s) returned status %d: %s", model, resp.StatusCode, string(bodyBytes))
		if (resp.StatusCode == http.StatusTooManyRequests ||
			resp.StatusCode == http.StatusNotFound ||
			resp.StatusCode >= 500) && i+1 < len(c.modelNames) && ctx.Err() == nil {
			log.Printf("[Gemini] Model %s returned HTTP %d, falling back to %s", model, resp.StatusCode, c.modelNames[i+1])
			continue
		}
		return nil, lastErr
	}
	return nil, lastErr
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
		if blankCount := strings.Count(dto.Code, "___BLANK___"); blankCount != 1 {
			return fmt.Errorf("code_completion questions must contain exactly 1 ___BLANK___ marker, got %d", blankCount)
		}
		if len(dto.CorrectIndices) != 1 {
			return fmt.Errorf("code_completion questions must have exactly 1 correct option, got %d", len(dto.CorrectIndices))
		}
		if err := ValidateBlankBoundaries(dto.Code, dto.Options[dto.CorrectIndices[0]]); err != nil {
			return err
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
		if strings.Count(codeToCheck, "[") != strings.Count(codeToCheck, "]") {
			return fmt.Errorf("code snippet has unbalanced square brackets")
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

	// 9. Anti-spoiler guard in question text for code_completion and multiple_choice
	if dto.Type == "code_completion" || dto.Type == "multiple_choice" {
		if err := ValidateNoAnswerSpoilerInQuestion(dto.Question, dto.Options, dto.CorrectIndices); err != nil {
			return err
		}
	}

	return nil
}

// ValidateBlankBoundaries ensures that substituting the correct option into ___BLANK___
// does not duplicate tokens immediately before or after the blank (e.g. "___BLANK___ SELECT" with answer "SELECT").
func ValidateBlankBoundaries(code, answer string) error {
	ans := strings.TrimSpace(answer)
	if ans == "" {
		return nil
	}

	for _, line := range strings.Split(code, "\n") {
		idx := strings.Index(line, "___BLANK___")
		if idx == -1 {
			continue
		}

		beforeRaw := strings.TrimSpace(line[:idx])
		afterRaw := strings.TrimSpace(line[idx+len("___BLANK___"):])

		beforeTrim := strings.TrimLeft(beforeRaw, "([{")
		afterTrim := strings.TrimRight(afterRaw, ")]};,")

		lowerAns := strings.ToLower(ans)
		lowerBefore := strings.ToLower(beforeTrim)
		lowerAfter := strings.ToLower(afterTrim)

		if lowerBefore != "" && (lowerBefore == lowerAns || strings.HasSuffix(lowerBefore, " "+lowerAns)) {
			return fmt.Errorf("blank boundary overlap: code before ___BLANK___ already ends with answer %q in line %q", ans, line)
		}
		if lowerAfter != "" && (lowerAfter == lowerAns || strings.HasPrefix(lowerAfter, lowerAns+" ")) {
			return fmt.Errorf("blank boundary overlap: code after ___BLANK___ already starts with answer %q in line %q", ans, line)
		}

		ansTokens := strings.Fields(lowerAns)
		beforeTokens := strings.Fields(lowerBefore)
		afterTokens := strings.Fields(lowerAfter)

		if len(ansTokens) > 0 && len(beforeTokens) > 0 {
			lastBefore := strings.TrimLeft(beforeTokens[len(beforeTokens)-1], "([{")
			firstAns := strings.TrimLeft(ansTokens[0], "([{")
			if lastBefore != "" && lastBefore == firstAns {
				return fmt.Errorf("blank boundary token overlap before ___BLANK___: token %q duplicated in line %q", firstAns, line)
			}
		}
		if len(ansTokens) > 0 && len(afterTokens) > 0 {
			lastAns := strings.TrimRight(ansTokens[len(ansTokens)-1], ")]};,")
			firstAfter := strings.TrimRight(afterTokens[0], ")]};,")
			if lastAns != "" && lastAns == firstAfter {
				return fmt.Errorf("blank boundary token overlap after ___BLANK___: token %q duplicated in line %q", lastAns, line)
			}
		}
	}
	return nil
}

// ValidateNoAnswerSpoilerInQuestion ensures the question prompt does not literally contain
// the correct answer or a unique distinguishing identifier/keyword of the correct answer.
func ValidateNoAnswerSpoilerInQuestion(question string, options []string, correctIndices []int) error {
	if len(correctIndices) != 1 {
		return nil
	}
	correctIdx := correctIndices[0]
	if correctIdx < 0 || correctIdx >= len(options) {
		return nil
	}

	ans := strings.TrimSpace(options[correctIdx])
	if len([]rune(ans)) < 2 || pureNumberRegex.MatchString(ans) {
		return nil
	}

	// 1. Check if full answer text appears verbatim inside question text at token boundaries
	if containsTokenCaseInsensitive(question, ans) {
		return fmt.Errorf("answer spoiler in question text: correct option %q is mentioned verbatim in question %q", ans, question)
	}

	// 2. Check distinguishing tokens (>= 3 chars) that appear ONLY in the correct option (0 wrong options)
	var wrongOpts []string
	for i, opt := range options {
		if i != correctIdx {
			wrongOpts = append(wrongOpts, strings.ToLower(strings.TrimSpace(opt)))
		}
	}

	tokens := identTokenRegex.FindAllString(ans, -1)
	for _, tok := range tokens {
		lowerTok := strings.ToLower(tok)
		if isGenericNonSpoilerToken(lowerTok) {
			continue
		}
		wrongHits := 0
		for _, w := range wrongOpts {
			if strings.Contains(w, lowerTok) {
				wrongHits++
			}
		}
		if wrongHits == 0 && containsTokenCaseInsensitive(question, tok) {
			return fmt.Errorf("answer spoiler in question text: distinguishing token %q of answer %q is leaked in question %q", tok, ans, question)
		}
	}

	return nil
}

func isASCIIIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == ':' || b == '-'
}

func containsTokenCaseInsensitive(text, token string) bool {
	lowerText := strings.ToLower(text)
	lowerTok := strings.ToLower(strings.TrimSpace(token))
	if lowerTok == "" || len(lowerTok) > len(lowerText) {
		return false
	}

	firstIsIdent := isASCIIIdentByte(lowerTok[0])
	lastIsIdent := isASCIIIdentByte(lowerTok[len(lowerTok)-1])

	startOffset := 0
	for startOffset <= len(lowerText)-len(lowerTok) {
		rel := strings.Index(lowerText[startOffset:], lowerTok)
		if rel == -1 {
			return false
		}
		pos := startOffset + rel
		end := pos + len(lowerTok)

		leftOK := true
		if pos > 0 && firstIsIdent && isASCIIIdentByte(lowerText[pos-1]) {
			leftOK = false
		}
		rightOK := true
		if end < len(lowerText) && lastIsIdent && isASCIIIdentByte(lowerText[end]) {
			rightOK = false
		}

		if leftOK && rightOK {
			return true
		}
		startOffset = pos + 1
	}
	return false
}

func isGenericNonSpoilerToken(lowerTok string) bool {
	switch lowerTok {
	case "true", "false", "null", "none", "nil", "void", "int", "str", "string", "bool",
		"main", "name", "user", "users", "data", "item", "items", "list", "text", "file",
		"err", "error", "val", "value", "key", "res", "result", "num", "arr", "obj":
		return true
	default:
		return false
	}
}
