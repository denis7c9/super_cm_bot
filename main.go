package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/agentbus"
	"github.com/denis1011101/super_cm_bot/internal/config"
	"github.com/denis1011101/super_cm_bot/internal/game"
	"github.com/denis1011101/super_cm_bot/internal/gemini"
	"github.com/denis1011101/super_cm_bot/internal/holiday"
	"github.com/denis1011101/super_cm_bot/internal/reminder"
	"github.com/denis1011101/super_cm_bot/internal/router"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	telegram "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/joho/godotenv"
	_ "github.com/mattn/go-sqlite3"
	"gopkg.in/natefinch/lumberjack.v2"
)

// agentBusTTL is how long a published status stays current. The bot re-stamps
// its last status every agentBusTTL/3 (see StartStatusHeartbeat), so a peer is
// marked stale only after it has missed several beats, i.e. genuinely stopped,
// not just been idle between replies.
const agentBusTTL = 15 * time.Minute

// releaseTag is set by the release build.
var releaseTag string

func main() {
	logDir := "logs"
	logFilePath := filepath.Join(logDir, "bot.log")

	if err := os.MkdirAll(logDir, os.ModePerm); err != nil {
		log.Fatalf("Failed to create log directory: %v", err)
	}

	log.SetOutput(&lumberjack.Logger{
		Filename:   logFilePath,
		MaxSize:    10,
		MaxBackups: 3,
		MaxAge:     28,
		Compress:   true,
	})

	if err := os.Setenv("SQLITE_TRACE", "1"); err != nil {
		log.Printf("Failed to set SQLITE_TRACE env: %v", err)
	}
	if err := os.Setenv("SQLITE_TRACE_FILE", logFilePath); err != nil {
		log.Printf("Failed to set SQLITE_TRACE_FILE env: %v", err)
	}

	if err := godotenv.Load(); err != nil {
		log.Fatalf("Error loading .env file")
	}

	runtimeConfig, err := config.Load()
	if err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}

	botToken := os.Getenv("BOT_TOKEN")
	if botToken == "" {
		log.Fatalf("BOT_TOKEN is not set in .env file")
	}

	bot, err := telegram.New(botToken, append(tg.PollingOptions(), telegram.WithSkipGetMe())...)
	if err != nil {
		log.Fatal(err)
	}
	initCtx, cancelInit := context.WithTimeout(context.Background(), 5*time.Second)
	self, err := bot.GetMe(initCtx)
	cancelInit()
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Authorized on account %s", self.Username)

	specificChatIDStr := os.Getenv("SPECIFIC_CHAT_ID")
	if specificChatIDStr == "" {
		log.Fatalf("SPECIFIC_CHAT_ID is not set in .env file")
	}
	specificChatID, err := strconv.ParseInt(specificChatIDStr, 10, 64)
	if err != nil {
		log.Fatalf("Invalid SPECIFIC_CHAT_ID: %v", err)
	}

	if runtimeConfig.ResetDB() {
		if err := storage.ResetDatabaseFiles("./data"); err != nil {
			log.Fatalf("Failed to reset development database: %v", err)
		}
		log.Println("DEV_RESET_DB: development database wiped, starting from an empty one")
	}

	db, err := storage.InitDB()
	if err != nil {
		log.Fatal("Ошибка инициализации базы данных: ", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Fatal("Ошибка закрытия базы данных: ", err)
		}
	}()

	if runtimeConfig.IsDevelopment() && runtimeConfig.FakeUserCount() > 0 {
		if err := storage.EnsureDevFakeUsers(db, specificChatID, runtimeConfig.FakeUserCount()); err != nil {
			log.Fatalf("Failed to seed development users: %v", err)
		}
		log.Printf("Ensured %d development test users", runtimeConfig.FakeUserCount())
	}

	if devUserID, devUserName, ok := runtimeConfig.DevUser(); ok {
		if err := storage.EnsureDevUser(db, specificChatID, devUserID, devUserName); err != nil {
			log.Fatalf("Failed to register development user: %v", err)
		}
		log.Printf("Ensured development user %d (%s)", devUserID, devUserName)
	}

	if err := tg.AnnounceRelease(db, bot, self.ID, specificChatID, releaseTag); err != nil {
		log.Printf("Release announcement failed: %v", err)
	}

	// Свои реплики бот должен видеть в контексте Gemini, хоть и не отвечает на них.
	messenger := tg.NewMessenger(bot, db)

	holiday.StartReminderRoutine(db, bot, self.ID, specificChatID)
	storage.StartBackupRoutine(db, &sync.Mutex{})
	storage.CheckPenLength(db)
	storage.StartGeminiMemoryCleanupRoutine(db, nil)
	storage.StartArchiveRoutine(db)
	tg.StartPenNameUpdateRoutine(db, bot)

	gameSvc := game.NewService(db, messenger, runtimeConfig.SpinCooldown())
	selectionScheduler := gameSvc.NewSelectionScheduler(specificChatID)
	go selectionScheduler.Run(context.Background())

	pendingReminders := reminder.NewPendingStore()

	geminiAgent := gemini.NewAgent(db, bot, self.Username)
	geminiAgent.SetPendingReminders(pendingReminders)
	startAgentBus(geminiAgent, self.Username)
	geminiAgent.SetAutoCommandHandler(selectionScheduler.TryAutomatic)
	reminder.StartRoutine(db, messenger, geminiAgent.GenerateReminderPhrase)
	jokeRefresher := gemini.NewGameJokeRefresher(gemini.GameJokeRefresherConfig{
		DB:        db,
		ChatID:    specificChatID,
		Generator: geminiAgent,
	})
	gameSvc.SetOnUserRegistered(jokeRefresher.NotifyNewPlayer)
	go jokeRefresher.Run(context.Background())

	updateRouter := router.New(router.Config{
		DB:               db,
		Messenger:        messenger,
		ChatID:           specificChatID,
		SelfID:           self.ID,
		SelfUsername:     self.Username,
		Game:             gameSvc,
		Scheduler:        selectionScheduler,
		Gemini:           geminiAgent,
		PendingReminders: pendingReminders,
	})
	bot.RegisterHandlerMatchFunc(func(*models.Update) bool { return true }, updateRouter.HandleUpdate)
	bot.Start(context.Background())
}

// startAgentBus exposes the shared status board over MCP and points this bot's
// own reporting at it. It is opt-in: with MCP_ADDR unset the bot behaves
// exactly as before.
func startAgentBus(agent *gemini.Agent, defaultName string) {
	addr := strings.TrimSpace(os.Getenv("MCP_ADDR"))
	if addr == "" {
		return
	}

	auth, err := agentbus.ParseAuth(os.Getenv("MCP_TOKENS"))
	if err != nil {
		log.Printf("agentbus: not starting, MCP_TOKENS is unusable: %v", err)
		return
	}

	selfName := strings.TrimSpace(os.Getenv("MCP_SELF"))
	if selfName == "" {
		selfName = defaultName
	}

	reg := agentbus.NewRegistry(agentBusTTL)
	agent.SetStatusBus(reg, selfName)
	agent.StartStatusHeartbeat(agentBusTTL / 3)

	if host, _, splitErr := net.SplitHostPort(addr); splitErr == nil && !isLoopbackHost(host) {
		log.Printf("agentbus: %s is not loopback - bearer tokens will cross the network in clear "+
			"unless a TLS terminating proxy sits in front of it", addr)
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           agentbus.Handler(reg, auth),
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("agentbus: serving MCP on %s as %q for %v", addr, selfName, auth.Bots())
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("agentbus: server stopped: %v", err)
		}
	}()
}

// isLoopbackHost reports whether an MCP_ADDR host part keeps traffic on the machine.
func isLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
