package worker

import (
	"context"
	"fmt"
	"log"
	"math/rand"
	"strings"
	"sync"
	"time"

	"github.com/PetroProg/tech-trainer/internal/ai"
	"github.com/PetroProg/tech-trainer/internal/config"
	"github.com/PetroProg/tech-trainer/internal/db"
	"github.com/PetroProg/tech-trainer/internal/models"
)

// Worker coordinates periodic checks, question pruning, and on-demand batch generation.
type Worker struct {
	cfg         *config.Config
	database    *db.DB
	aiClient    ai.AIClient
	triggerChan chan struct{}
	mu          sync.RWMutex
	status      models.OllamaStatus
}

// NewWorker initializes a new background worker instance.
func NewWorker(cfg *config.Config, database *db.DB, aiClient ai.AIClient) *Worker {
	return &Worker{
		cfg:         cfg,
		database:    database,
		aiClient:    aiClient,
		triggerChan: make(chan struct{}, 1),
		status: models.OllamaStatus{
			ModelName: aiClient.GetModelName(),
		},
	}
}

// Start begins the background check loop and scheduled tickers.
func (w *Worker) Start(ctx context.Context) {
	log.Printf("[Worker] Background worker started. AI Model: %s (Provider: %s), Check interval: %v, Threshold: < %d, Target pool: %d/category",
		w.aiClient.GetModelName(), w.cfg.AIProvider, w.cfg.CheckIntervalHours, w.cfg.MinCategoryBuffer, w.cfg.BatchSize)

	// Initial startup check after 2 seconds so empty categories start refilling immediately
	go func() {
		time.Sleep(2 * time.Second)
		w.TriggerManual()
	}()

	ticker := time.NewTicker(w.cfg.CheckIntervalHours)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Println("[Worker] Worker stopped.")
			return
		case <-ticker.C:
			w.checkAndGenerate(ctx, "periodic_ticker")
		case <-w.triggerChan:
			w.checkAndGenerate(ctx, "manual_trigger")
		}
	}
}

// TriggerManual signals the worker to start an immediate check and refill if any category is below threshold.
func (w *Worker) TriggerManual() bool {
	select {
	case w.triggerChan <- struct{}{}:
		return true
	default:
		return false
	}
}

// GetStatus returns the current thread-safe worker status snapshot.
func (w *Worker) GetStatus() models.OllamaStatus {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.status
}

// updateStatus mutates the worker status state.
func (w *Worker) updateStatus(online, running bool, result string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.status.IsOnline = online
	w.status.IsRunning = running
	w.status.LastCheck = time.Now()
	if result != "" {
		w.status.LastResult = result
	}
}

// checkAndGenerate enforces the question retention policy and triggers generation ONLY when a category has < 15 questions.
func (w *Worker) checkAndGenerate(ctx context.Context, source string) {
	w.mu.Lock()
	if w.status.IsRunning {
		w.mu.Unlock()
		log.Println("[Worker] Generation already in progress, skipping trigger")
		return
	}
	w.mu.Unlock()

	pruned, err := w.database.PruneExpiredQuestions()
	if err != nil {
		log.Printf("[Worker] Error pruning expired questions: %v", err)
	} else if pruned > 0 {
		log.Printf("[Worker] Pruned %d expired questions (answered > 24 hours ago)", pruned)
	}

	categories, err := w.database.GetCategories()
	if err != nil {
		log.Printf("[Worker] Failed to query categories: %v", err)
		return
	}

	var needRefill []models.Category
	for _, c := range categories {
		if c.AvailableQuestions < w.cfg.MinCategoryBuffer {
			needRefill = append(needRefill, c)
		}
	}

	if len(needRefill) == 0 {
		log.Printf("[Worker] All categories have >= %d questions. AI generator will not be launched. (source: %s)",
			w.cfg.MinCategoryBuffer, source)
		w.updateStatus(true, false, fmt.Sprintf("All categories healthy (>= %d questions). %s idle.", w.cfg.MinCategoryBuffer, w.aiClient.GetModelName()))
		return
	}

	isOnline := w.aiClient.Ping(ctx)
	w.updateStatus(isOnline, false, "")

	if !isOnline {
		log.Printf("[Worker] Category refill needed (< %d), but AI service %s is offline. Will retry later.",
			w.cfg.MinCategoryBuffer, w.aiClient.GetModelName())
		w.updateStatus(false, false, fmt.Sprintf("AI service %s unreachable (refill pending for %d categories)", w.aiClient.GetModelName(), len(needRefill)))
		return
	}

	log.Printf("[Worker] AI model %s is online! %d categories have < %d questions. Refilling up to %d questions in round-robin...",
		w.aiClient.GetModelName(), len(needRefill), w.cfg.MinCategoryBuffer, w.cfg.BatchSize)

	w.updateStatus(true, true, fmt.Sprintf("Refilling pool up to %d questions for %d categories via %s...", w.cfg.BatchSize, len(needRefill), w.aiClient.GetModelName()))
	w.generateCategoryBatches(ctx, needRefill)
}

// generateCategoryBatches produces questions in round-robin across categories so all categories fill evenly.
func (w *Worker) generateCategoryBatches(ctx context.Context, categories []models.Category) {
	if len(categories) == 0 {
		w.updateStatus(true, false, "No categories requiring refill")
		return
	}

	defer func() {
		_ = w.aiClient.UnloadModel(context.Background())
		log.Printf("[Worker] Completed batch session for AI model %s.", w.aiClient.GetModelName())
	}()

	targetPerCategory := w.cfg.BatchSize
	totalGenerated := 0
	totalSaved := 0

	sleepDur := 1 * time.Second
	if w.cfg.AIProvider == "gemini" {
		sleepDur = 4500 * time.Millisecond
	}

	// Track current available count per category for round-robin filling
	currentCounts := make(map[int64]int)
	maxNeeded := 0
	for _, cat := range categories {
		currentCounts[cat.ID] = cat.AvailableQuestions
		need := targetPerCategory - cat.AvailableQuestions
		if need > maxNeeded {
			maxNeeded = need
		}
	}

	for round := 0; round < maxNeeded; round++ {
		anyNeedInRound := false

		for _, cat := range categories {
			if currentCounts[cat.ID] >= targetPerCategory {
				continue
			}
			anyNeedInRound = true

			select {
			case <-ctx.Done():
				w.updateStatus(true, false, "Generation canceled (shutdown)")
				return
			default:
			}

			lowerPrompt := strings.ToLower(cat.PromptInstructions)
			isInfra := cat.Slug == "cisco-networking" || cat.Slug == "docker-and-containers" || cat.Slug == "devops-linux" || cat.Slug == "sql"
			isOnlyJunior := cat.Slug == "rust" || cat.Slug == "assembly" || strings.Contains(lowerPrompt, "only junior")

			diff := "junior"
			if isInfra || strings.Contains(lowerPrompt, "only middle") {
				diff = "middle"
			} else if !isOnlyJunior && rand.Float64() < 0.5 {
				diff = "middle"
			}

			// Choose question format: ~65% code_completion (___BLANK___), ~25% code_analysis (output), ~10% multiple_choice
			roll := rand.Float64()
			formatDirective := "\n\nЗАДАНИЕ НА ФОРМАТ: Сгенерируй задачу типа \"code_completion\" (вставка блока в код). В поле \"code\" обязательно используй маркер ___BLANK___ на месте ключевой конструкции/команды, а в \"options\" дай 4 коротких варианта кода для вставки."
			if roll >= 0.65 && roll < 0.90 {
				formatDirective = "\n\nЗАДАНИЕ НА ФОРМАТ: Сгенерируй задачу типа \"code_analysis\" (предсказание результата/вывода короткого кода 3-7 строк на русском языке)."
			} else if roll >= 0.90 {
				formatDirective = "\n\nЗАДАНИЕ НА ФОРМАТ: Сгенерируй задачу типа \"multiple_choice\" (короткий практический вопрос на русском языке с 4 короткими командами или ответами, поле \"code\" пустое)."
			}

			instructions := cat.PromptInstructions + formatDirective
			recentTitles, err := w.database.GetRecentQuestionTitles(cat.ID, 8)
			if err == nil && len(recentTitles) > 0 {
				instructions += "\n\nИЗБЕГАЙ ПОВТОРЕНИЯ СЛЕДУЮЩИХ НЕДАВНИХ ВОПРОСОВ В ЭТОЙ КАТЕГОРИИ:\n"
				for _, t := range recentTitles {
					instructions += fmt.Sprintf("- %s\n", t)
				}
			}

			var dto *models.GeneratedQuestionDTO
			var genErr error
			for attempt := 0; attempt < 2; attempt++ {
				genCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
				dto, genErr = w.aiClient.GenerateQuestion(genCtx, cat.Name, instructions, diff)
				cancel()
				if genErr == nil {
					break
				}
				if attempt == 0 && strings.Contains(genErr.Error(), "validation error:") {
					log.Printf("[Worker] Validation rejected question for %s (%v), retrying immediately...", cat.Name, genErr)
					time.Sleep(1500 * time.Millisecond)
					continue
				}
				break
			}

			if genErr != nil {
				log.Printf("[Worker] Error generating question for %s: %v", cat.Name, genErr)
				time.Sleep(2 * time.Second)
				continue
			}

			totalGenerated++
			saved, err := w.database.SaveGeneratedQuestion(*dto, cat.ID)
			if err != nil {
				log.Printf("[Worker] Failed to save question: %v", err)
			} else if saved {
				currentCounts[cat.ID]++
				totalSaved++
				log.Printf("[Worker] [%s %d/%d] Saved question (diff=%s, type=%s)",
					cat.Name, currentCounts[cat.ID], targetPerCategory, dto.Difficulty, dto.Type)
				w.updateStatus(true, true, fmt.Sprintf("Generated %d questions (%s: %d/%d)", totalSaved, cat.Name, currentCounts[cat.ID], targetPerCategory))
			} else {
				log.Printf("[Worker] Duplicate question skipped for %s", cat.Name)
			}

			time.Sleep(sleepDur)
		}

		if !anyNeedInRound {
			break
		}
	}

	resultMsg := fmt.Sprintf("Batch complete: generated %d, saved %d questions across %d categories (%s)", totalGenerated, totalSaved, len(categories), w.aiClient.GetModelName())
	log.Printf("[Worker] %s", resultMsg)
	w.updateStatus(true, false, resultMsg)
}
