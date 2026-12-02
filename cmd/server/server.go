package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"sync"

	waLog "go.mau.fi/whatsmeow/util/log"

	"wacalls/internal/ai/events"
	"wacalls/internal/ai/fabric"
	"wacalls/internal/ai/gateway"
	"wacalls/internal/ai/provider"
	"wacalls/internal/ai/session"
	"wacalls/internal/platform/dialer"
	"wacalls/internal/platform/instance"
)

type server struct {
	broker      *Broker
	queue       *transferQueue // fila/trava das transferências (transferqueue.go); use transfers()
	queueOnce   sync.Once
	sessions    *SessionManager
	log         *slog.Logger
	staticDir   string

	// Camada proprietária de IA
	aiSessions  *session.Registry
	aiProviders *provider.Registry
	aiEvents    *events.Bus
	aiGateway   *gateway.VoiceGateway
	aiFabric    *fabric.Fabric

	// Camada de produto White-Label
	instanceMgr *instance.Manager

	// Camada do Discador (Dialer/Orchestration)
	dialerQueue *dialer.Queue
	dialerSched *dialer.Scheduler
	idemReg     *dialer.IdempotencyRegistry
	jobStates   *dialer.JobStateMachine
	costEngine  *dialer.OperationCostEngine

	// SIP Gateway e MCP do Upstream
	sipGW       *SIPGateway
	apiMux      *http.ServeMux // usado pelo MCP para despachar as ferramentas em processo
}

// newServer monta o provedor de banco (Postgres, 1 banco por sessão no estilo
// WAHA), abre o banco principal e inicializa o gerenciador de sessões.
func newServer(ctx context.Context, pgURL, pgNamespace, staticDir string, maxCalls int, log *slog.Logger) (*server, error) {
	waLogger := waLog.Noop
	if log.Enabled(ctx, slog.LevelDebug) {
		waLogger = waLog.Stdout("WA", "DEBUG", true)
	}
	// captura o nonce do catálogo Business (notification que o whatsmeow não trata)
	waLogger = newNonceTapLogger(waLogger)

	dbProv, err := newDBProvider(ctx, pgURL, pgNamespace, waLogger, log)
	if err != nil {
		return nil, err
	}

	mainDB, err := dbProv.openMainDB(ctx)
	if err != nil {
		return nil, err
	}
	store, err := newSessionStore(ctx, mainDB)
	if err != nil {
		return nil, err
	}

	// Inicialização da Camada de IA
	aiReg := session.NewRegistry()
	aiProvs := provider.NewRegistry()
	aiBus := events.NewBus()

	xaiKey := os.Getenv("WACALLS_XAI_KEY")
	aiProvs.Register("grok_realtime", xaiKey, func() provider.Provider {
		return provider.NewGrokRealtime(xaiKey, log)
	})
	geminiKey := os.Getenv("WACALLS_GEMINI_KEY")
	aiProvs.Register("gemini_realtime", geminiKey, func() provider.Provider {
		return provider.NewGeminiRealtime(geminiKey, log)
	})
	aiProvs.Register("loopback", "", func() provider.Provider {
		return provider.NewLoopbackProvider(log)
	})

	aiGW := gateway.NewVoiceGateway(aiReg, aiProvs, aiBus, log)
	aiFabric := fabric.NewFabric(aiProvs, log)

	broker := NewBroker()
	mgr := newSessionManager(ctx, dbProv, broker, store, waLogger, log, maxCalls)
	mgr.aiGateway = aiGW // injeta o gateway na gerência de sessões

	// Inicialização do InstanceManager
	instMgr := instance.NewManager(mainDB, mgr)
	mgr.instanceMgr = instMgr

	// Inicializa a camada de Discador (Dialer/Orchestration)
	engine := dialer.NewInMemReservationEngine()
	dialerQueue := dialer.NewQueue(engine)
	idemReg := dialer.NewIdempotencyRegistry()
	jobStates := dialer.NewJobStateMachine()
	costEngine := dialer.NewOperationCostEngine()
	dialerSched := dialer.NewScheduler(dialerQueue, mgr, log)

	// Inicia o scheduler em background
	go dialerSched.Start(ctx)

	broker.SessionsFn = mgr.infos
	broker.AccountForSession = mgr.accountIDForSession
	broker.HostForSession = mgr.hostForSession
	broker.InboxForSession = mgr.inboxIDForSession

	// Gateway SIP: o PBX/softphone do cliente se registra aqui (modelo Wavoip).
	// Endereço configurável por WACALLS_SIP_ADDR (padrão 0.0.0.0:5060).
	sipAddr := os.Getenv("WACALLS_SIP_ADDR")
	if sipAddr == "" {
		sipAddr = "0.0.0.0:5060"
	}
	sipGateway, err := NewSIPGateway(mgr, log)
	if err != nil {
		log.Error("SIP gateway init failed", "err", err)
	} else {
		mgr.sipInbound = sipGateway.handleInboundCall
		mgr.sipAgentCount = sipGateway.agentCount
		mgr.sipExtApply = sipGateway.applyExtRegistration
		mgr.sipExtRemove = sipGateway.removeExtRegistration
		_ = sipGateway.Start(ctx, sipAddr)
	}

	return &server{
		broker:      broker,
		sessions:    mgr,
		log:         log,
		staticDir:   staticDir,
		aiSessions:  aiReg,
		aiProviders: aiProvs,
		aiEvents:    aiBus,
		aiGateway:   aiGW,
		aiFabric:    aiFabric,
		instanceMgr: instMgr,
		dialerQueue: dialerQueue,
		dialerSched: dialerSched,
		idemReg:     idemReg,
		jobStates:   jobStates,
		costEngine:  costEngine,
		sipGW:       sipGateway,
	}, nil
}
