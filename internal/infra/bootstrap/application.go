package bootstrap

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	authBaseCore "github.com/WilsonSayago/authBase/v4/core"
	authBaseServices "github.com/WilsonSayago/authBase/v4/core/services"
	"github.com/WilsonSayago/authBase/v4/infra/config/properties"
	"github.com/WilsonSayago/authBase/v4/infra/secundary"
	initModules "github.com/WilsonSayago/initModules/v2"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
	"github.com/gregperez/hachikapp-backend/internal/infra/audit"
	"github.com/gregperez/hachikapp-backend/internal/infra/config"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/appconfig"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/sql"
	applifecycle "github.com/gregperez/hachikapp-backend/internal/infra/lifecycle"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/ginadapter"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/mailer"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/oidcclient"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/oidccrypto"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/passwordcheck"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/ratelimit"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/accessstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/accounttokenstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/auditstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/consultationstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/dao"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/invitationstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/notifystore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/oidcstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/petstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/refreshstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/settingsstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/tagstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/vaccinestore"
)

// Options configures one isolated Application instance.
type Options struct {
	Config           appconfig.Config
	JWT              properties.Jwt
	Logger           *slog.Logger
	DB               *database.PostgresPgx
	TranslationFiles []string
	SkipMigrate      bool
	SkipPurger       bool
	SkipListen       bool
	SkipDatabaseLife bool
}

// Application is the isolated composition root for one process unit.
type Application struct {
	Config    appconfig.Config
	Container *initModules.Container
	App       *initModules.App
	Logger    *slog.Logger
	DB        *database.PostgresPgx
	Engine    *gin.Engine
	Server    *http.Server
	Gate      *ReadyGate
	HTTP      *HTTPLifecycle
	Translate *config.Translate

	TokenManager *authBaseServices.TokenManager
	Users        ports.UserPort
	Mailer       ports.Mailer
	UserUseCase  core.UserUseCase

	refreshStore     *refreshstore.Store
	accountJobs      *mailer.Async
	sessionPurger    *applifecycle.ExpiredSessionPurger
	auditPurger      *applifecycle.AuditEventPurger
	oidcPurger       *applifecycle.OIDCTransactionPurger
	tagPurger        *applifecycle.TagRetentionPurger
	vaccineReminders *applifecycle.VaccineReminderDispatcher
	dispatcher       *applifecycle.NotificationDispatcher
	oidcService      *services.OIDCService
	lifecycleNames   []string
}

// NewApplication wires one isolated process. It does not start goroutines,
// listen on ports, or mutate process-wide singletons.
func NewApplication(opts Options) (*Application, error) {
	if opts.Logger == nil {
		return nil, fmt.Errorf("logger is required")
	}
	if err := opts.JWT.Validate(); err != nil {
		return nil, fmt.Errorf("invalid jwt configuration: %w", err)
	}
	if err := opts.Config.Validate(); err != nil {
		return nil, err
	}

	db := opts.DB
	ownedDB := false
	if db == nil {
		opened, err := database.OpenPool(context.Background(), opts.Config.Database)
		if err != nil {
			return nil, fmt.Errorf("open database: %w", err)
		}
		db = opened
		ownedDB = true
	}
	released := false
	defer func() {
		if ownedDB && !released {
			db.Close()
		}
	}()

	if !opts.SkipMigrate {
		dsn, err := opts.Config.Database.DSN()
		if err != nil {
			return nil, err
		}
		if err := sql.Migrate(opts.Config.Database.MigrationsPath, dsn); err != nil {
			return nil, fmt.Errorf("migrate: %w", err)
		}
	}

	container := initModules.NewContainer()
	app := initModules.NewApp()
	application := &Application{
		Config:    opts.Config,
		Container: container,
		App:       app,
		Logger:    opts.Logger,
		DB:        db,
	}

	if err := application.wire(opts); err != nil {
		return nil, err
	}
	application.registerLifecycles(opts)
	released = true
	return application, nil
}

func (a *Application) wire(opts Options) error {
	validation := secundary.NewValidationService()
	refreshStore := refreshstore.New(a.DB)
	users := repositories.NewUserRepository(
		dao.NewUserDao(a.DB),
		dao.NewRoleDao(a.DB),
		dao.NewUserRoleDao(a.DB),
		validation,
		refreshStore,
	)
	roles := repositories.NewRoleRepository(dao.NewRoleDao(a.DB))

	material, err := newTokenMaterial(opts.JWT, opts.Config.Auth.TokenKeys)
	if err != nil {
		return fmt.Errorf("token crypto: %w", err)
	}
	tokens, err := authBaseServices.NewTokenManagerWithCrypto(opts.JWT, material.Crypto)
	if err != nil {
		return fmt.Errorf("token manager: %w", err)
	}
	authn, err := authBaseServices.NewAuthenticationServiceWithCrypto[domain.User](
		users,
		users,
		refreshStore,
		validation,
		opts.JWT,
		material.Crypto,
	)
	if err != nil {
		return fmt.Errorf("authentication service: %w", err)
	}
	auditStore := auditstore.New(a.DB)
	settingsStore := settingsstore.New(a.DB)
	recorder, err := audit.NewRecorder(a.Logger, auditStore)
	if err != nil {
		return fmt.Errorf("audit recorder: %w", err)
	}
	authn.WithSecurityEvents(recorder)
	authz, err := authBaseServices.NewAuthorization[domain.User, *ginadapter.Context](users, tokens)
	if err != nil {
		return fmt.Errorf("authorization service: %w", err)
	}
	blocklist := passwordcheck.NewOffline(opts.Config.Auth.PasswordBlocklist)
	accessStore := accessstore.New(a.DB)
	// One settings service is the signup switch and the password policy of
	// every password creation and change: each asks it per request, so an
	// admin's change in Ajustes applies without a restart.
	settingsUseCase := services.NewSettingsService(settingsStore, recorder, opts.Config.Signup.Enabled).
		WithLogger(a.Logger)
	userUseCase := services.NewUserService(users, validation, recorder, blocklist).
		WithAccess(accessStore).
		WithPasswordPolicy(settingsUseCase)
	sessionUseCase := services.NewSessionService(refreshStore)
	auditUseCase := services.NewAuditService(auditStore)
	petStore := petstore.New(a.DB)
	photoStore := petstore.NewPhotoStore(a.DB)
	petUseCase := services.NewPetService(petStore, photoStore).WithProfiles(accessStore)
	vaccineLoc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		return fmt.Errorf("load vaccine time zone: %w", err)
	}
	vaccineUseCase, dewormingUseCase := newDoseUseCases(vaccinestore.New(a.DB), petStore, accessStore, accessStore, vaccineLoc)
	consultationStore := consultationstore.New(a.DB)
	consultationUseCase, historyUseCase := newHistoryUseCases(consultationStore, consultationStore, petStore, accessStore, accessStore, vaccineLoc)
	tagStore := tagstore.New(a.DB)
	tagUseCase := services.NewTagService(tagStore, petStore, rand.Reader)
	publicTagUseCase := services.NewPublicTagService(tagStore, tagStore, petStore, photoStore, []byte(opts.Config.Public.VisitorPepper), rand.Reader).
		WithEmailNotifications(opts.Config.Notifications.Enabled)
	notificationUseCase := services.NewNotificationService(notifystore.New(a.DB), nil)
	a.Mailer = mailer.FromConfig(opts.Config, a.Logger)
	// Invitation emails go straight through the mailer (they are not
	// notifications): whatever NOTIFICATIONS_ENABLED says, an invited walker
	// needs the link.
	invitationStore := invitationstore.New(a.DB)
	userUseCase.WithInvitations(invitationStore)
	invitationUseCase := services.NewInvitationService(
		invitationStore, users, accessStore, a.Mailer, validation, blocklist,
		opts.Config.Public.BaseURL, rand.Reader,
	).WithPasswordPolicy(settingsUseCase)
	accessUseCase := services.NewAccessService(accessStore, petStore, tagStore, users, recorder).
		WithWalkerInviter(invitationUseCase).
		WithInvitationRenewer(invitationUseCase)
	sharedUseCase := services.NewSharedService(accessStore, accessStore, petStore, photoStore, users, vaccineLoc)
	mailerKind := "log"
	switch {
	case opts.Config.Notifications.Resend.APIKey != "":
		mailerKind = "resend"
	case opts.Config.Notifications.SMTP.Host != "":
		mailerKind = "smtp"
	}
	a.Logger.Info("notifications configured", "enabled", opts.Config.Notifications.Enabled, "mailer", mailerKind)
	roleUseCase := authBaseServices.GetRoleServiceInstance(roles)

	// Public signup and password recovery. Deactivating an account clears its
	// pending signup so an old verification link cannot reactivate it.
	accountStore := accounttokenstore.New(a.DB, refreshStore)
	userUseCase.WithPendingSignups(accountStore)
	accountJobs, err := a.newAccountJobs()
	if err != nil {
		return err
	}
	// Own instance: anonymous signup traffic must not evict login or public
	// tag entries through the shared MaxEntries LRU.
	accountLimiter, err := ratelimit.NewMemory(ratelimit.Config{
		Scopes:     ratelimit.AccountScopes(),
		MaxEntries: opts.Config.Auth.RateLimitMaxEntries,
	})
	if err != nil {
		return fmt.Errorf("account limiter: %w", err)
	}
	accountPepper := []byte(opts.Config.Public.VisitorPepper)
	// The account work after the state lookup (link, audit, email) runs in
	// accountJobs, which sends through the configured mailer. Whether signup
	// is open is the settings switch, which the account controller asks on
	// every request (SIGNUP_ENABLED is only its default), so an admin's change
	// applies without a restart.
	signupUseCase := services.NewSignupService(
		accountStore, a.Mailer, validation, blocklist, accountLimiter, recorder,
		accountPepper, opts.Config.Public.BaseURL, rand.Reader,
	).WithLogger(a.Logger).WithJobs(accountJobs).WithPasswordPolicy(settingsUseCase)
	// Same hasher as authBase's login (validation), so the dummy hash the
	// unverified-login check compares against has the same cost.
	recoveryUseCase := services.NewPasswordRecoveryService(
		accountStore, users, a.Mailer, validation, blocklist, accountLimiter, recorder,
		accountPepper, opts.Config.Public.BaseURL, rand.Reader,
	).WithLogger(a.Logger).WithJobs(accountJobs).WithPasswordPolicy(settingsUseCase)

	limiter, err := ratelimit.NewMemory(ratelimit.Config{
		Scopes: map[ports.LoginLimitScope]ratelimit.ScopeConfig{
			ports.LoginLimitAccount: {
				Limit:  opts.Config.Auth.LoginAccountLimit,
				Window: opts.Config.Auth.RateLimitWindow,
			},
			ports.LoginLimitOrigin: {
				Limit:  opts.Config.Auth.LoginOriginLimit,
				Window: opts.Config.Auth.RateLimitWindow,
			},
			ports.RefreshLimitFamily: {
				Limit:  opts.Config.Auth.RefreshFamilyLimit,
				Window: opts.Config.Auth.RateLimitWindow,
			},
		},
		MaxEntries: opts.Config.Auth.RateLimitMaxEntries,
	})
	if err != nil {
		return fmt.Errorf("login limiter: %w", err)
	}
	// Separate instance: anonymous public traffic must never evict login/refresh
	// entries through the shared MaxEntries LRU. Limits are fixed (per IP).
	publicScopes := ratelimit.PublicTagScopes()
	for scope, policy := range ratelimit.InvitationScopes() {
		publicScopes[scope] = policy
	}
	publicLimiter, err := ratelimit.NewMemory(ratelimit.Config{
		Scopes:     publicScopes,
		MaxEntries: opts.Config.Auth.RateLimitMaxEntries,
	})
	if err != nil {
		return fmt.Errorf("public limiter: %w", err)
	}
	// Separate instance keyed by vet account id (chip lookups).
	accessLimiter, err := ratelimit.NewMemory(ratelimit.Config{
		Scopes:     ratelimit.AccessScopes(),
		MaxEntries: opts.Config.Auth.RateLimitMaxEntries,
	})
	if err != nil {
		return fmt.Errorf("access limiter: %w", err)
	}
	originResolver, err := controller.NewClientOriginResolver(opts.Config.Auth.TrustedProxyCIDRs)
	if err != nil {
		return fmt.Errorf("client origin resolver: %w", err)
	}
	if warning := opts.Config.TrustedProxyWarning(); warning != "" {
		a.Logger.Warn(warning)
	}
	if warning := opts.Config.ResendSenderWarning(); warning != "" {
		a.Logger.Warn(warning)
	}
	if err := a.wireOIDC(opts, users, accessStore, authn, recorder, recorder); err != nil {
		return err
	}

	translate := config.NewTranslate(a.Logger, opts.TranslationFiles...)
	gate := NewReadyGate(a.DB)
	engine := NewEngine(HTTPDeps{
		Config: opts.Config,
		Gate:   gate,
		Logger: a.Logger,
		JWKS:   material.JWKS,
		Register: func(r *gin.Engine) {
			registerRoutes(r, routeDeps{
				Authn:          authn,
				Authz:          authz,
				Users:          userUseCase,
				Roles:          roleUseCase,
				Tokens:         tokens,
				Translate:      translate,
				Limiter:        limiter,
				PublicLimiter:  publicLimiter,
				OriginResolver: originResolver,
				OIDC:           a.oidcService,
				OIDCConfig:     opts.Config.Auth.OIDC,
				SecureCookie:   opts.Config.IsProduction(),
				Sessions:       sessionUseCase,
				Audits:         auditUseCase,
				Settings:       settingsUseCase,
				Pets:           petUseCase,
				Vaccines:       vaccineUseCase,
				VetVaccines:    vaccineUseCase,
				Dewormings:     dewormingUseCase,
				VetDewormings:  dewormingUseCase,
				Consultations:  consultationUseCase,
				VetConsults:    consultationUseCase,
				History:        historyUseCase,
				Tags:           tagUseCase,
				PublicTags:     publicTagUseCase,
				Notifications:  notificationUseCase,
				Access:         accessUseCase,
				Invitations:    invitationUseCase,
				AccessLimiter:  accessLimiter,
				Shared:         sharedUseCase,
				Signup:         signupUseCase,
				Recovery:       recoveryUseCase,
				SignupEnabled:  opts.Config.Signup.Enabled,
				SignupSwitch:   settingsUseCase,
				PasswordPolicy: settingsUseCase,
				AccountLimiter: accountLimiter,
				PublicBaseURL:  opts.Config.Public.BaseURL,
				VisitorPepper:  []byte(opts.Config.Public.VisitorPepper),
			})
		},
	})
	server := NewHTTPServer(opts.Config.Server, engine)

	a.Engine = engine
	a.Server = server
	a.Gate = gate
	a.Translate = translate
	a.TokenManager = tokens
	a.Users = users
	a.UserUseCase = userUseCase
	a.HTTP = NewHTTPLifecycle(server, gate, a.Logger)
	a.refreshStore = refreshStore
	if !opts.SkipPurger {
		purger, err := applifecycle.NewExpiredSessionPurger(refreshStore, applifecycle.ExpiredSessionPurgerConfig{
			Interval:   opts.Config.Auth.SessionPurgeInterval,
			Retention:  opts.Config.Auth.SessionPurgeRetention,
			MaxBatches: opts.Config.Auth.SessionPurgeMaxBatches,
		}, a.Logger)
		if err != nil {
			return fmt.Errorf("session purger: %w", err)
		}
		a.sessionPurger = purger
		auditPurger, err := applifecycle.NewAuditEventPurger(auditStore, applifecycle.AuditEventPurgerConfig{
			Interval:   opts.Config.Auth.AuditPurgeInterval,
			Retention:  opts.Config.Auth.AuditRetention,
			MaxBatches: opts.Config.Auth.AuditPurgeMaxBatches,
		}, a.Logger)
		if err != nil {
			return fmt.Errorf("audit purger: %w", err)
		}
		a.auditPurger = auditPurger
		// Retention is a privacy guarantee: independent of NOTIFICATIONS_ENABLED.
		tagPurger, err := applifecycle.NewTagRetentionPurger(tagstore.New(a.DB), applifecycle.TagRetentionPurgerConfig{
			Interval: 24 * time.Hour,
		}, a.Logger)
		if err != nil {
			return fmt.Errorf("tag retention purger: %w", err)
		}
		a.tagPurger = tagPurger
		// Panel notices are always created; EmailEnabled only controls the email.
		reminders, err := applifecycle.NewVaccineReminderDispatcher(vaccinestore.New(a.DB), applifecycle.VaccineReminderDispatcherConfig{
			Interval:     15 * time.Minute,
			BatchSize:    50,
			StaleAfter:   72 * time.Hour,
			EmailEnabled: opts.Config.Notifications.Enabled,
		}, a.Logger)
		if err != nil {
			return fmt.Errorf("vaccine reminder dispatcher: %w", err)
		}
		a.vaccineReminders = reminders
	}
	if dispatcherEnabled(opts) {
		loc, err := time.LoadLocation("America/Santiago")
		if err != nil {
			a.Logger.Warn("America/Santiago timezone unavailable, using fixed UTC-3", "err", err)
			loc = time.FixedZone("America/Santiago", -3*60*60)
		}
		dispatcher, err := applifecycle.NewNotificationDispatcher(notifystore.New(a.DB), a.Mailer, applifecycle.NotificationDispatcherConfig{
			Interval:  5 * time.Second,
			BatchSize: 20,
			Lease:     domain.DeliveryLease,
			BaseURL:   opts.Config.Public.BaseURL,
			Location:  loc,
		}, a.Logger)
		if err != nil {
			return fmt.Errorf("notification dispatcher: %w", err)
		}
		a.dispatcher = dispatcher
	}
	return nil
}

func (a *Application) registerLifecycles(opts Options) {
	if !opts.SkipDatabaseLife {
		a.App.Register(NewDatabaseLifecycle(a.DB, a.Logger))
		a.lifecycleNames = append(a.lifecycleNames, "database")
	}
	a.App.Register(NewTranslateLifecycle(a.Translate))
	a.lifecycleNames = append(a.lifecycleNames, "translations")
	if a.sessionPurger != nil {
		a.App.Register(a.sessionPurger)
		a.lifecycleNames = append(a.lifecycleNames, "session-purger")
	}
	if a.auditPurger != nil {
		a.App.Register(a.auditPurger)
		a.lifecycleNames = append(a.lifecycleNames, "audit-purger")
	}
	if a.tagPurger != nil {
		a.App.Register(a.tagPurger)
		a.lifecycleNames = append(a.lifecycleNames, "tag-retention-purger")
	}
	if a.vaccineReminders != nil {
		a.App.Register(a.vaccineReminders)
		a.lifecycleNames = append(a.lifecycleNames, "vaccine-reminder-dispatcher")
	}
	if a.dispatcher != nil {
		a.App.Register(a.dispatcher)
		a.lifecycleNames = append(a.lifecycleNames, "notification-dispatcher")
	}
	if a.oidcPurger != nil {
		a.App.Register(a.oidcPurger)
		a.lifecycleNames = append(a.lifecycleNames, "oidc-purger")
	}
	if a.accountJobs != nil {
		// Registered before http: stopped after it, so the emails of the
		// last requests are still queued and drained.
		a.App.Register(NewMailerLifecycle(a.accountJobs))
		a.lifecycleNames = append(a.lifecycleNames, "account-jobs")
	}
	if !opts.SkipListen {
		a.App.Register(a.HTTP)
		a.lifecycleNames = append(a.lifecycleNames, "http")
	}
}

// LifecycleNames reports registration order (start order; stop is the reverse).
func (a *Application) LifecycleNames() []string {
	return append([]string(nil), a.lifecycleNames...)
}

func (a *Application) Run(ctx context.Context) error {
	return a.App.RunContext(ctx, initModules.RunOptions{
		RunLifecycles: true,
		StopTimeout:   a.Config.Server.ShutdownTimeout,
	})
}

func (a *Application) RunWithSignals(ctx context.Context) error {
	return a.App.RunWithSignals(ctx, initModules.RunOptions{
		RunLifecycles: true,
		StopTimeout:   a.Config.Server.ShutdownTimeout,
	})
}

type routeDeps struct {
	Authn          authBaseCore.AuthenticationUseCase
	Authz          authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context]
	Users          core.UserUseCase
	Roles          authBaseCore.RoleUseCase
	Tokens         *authBaseServices.TokenManager
	Translate      config.ITranslate
	Limiter        ports.LoginLimiter
	PublicLimiter  ports.LoginLimiter
	OriginResolver *controller.ClientOriginResolver
	OIDC           *services.OIDCService
	OIDCConfig     appconfig.OIDCConfig
	SecureCookie   bool
	Sessions       core.SessionUseCase
	Audits         core.AuditUseCase
	Settings       core.SettingsUseCase
	Pets           core.PetUseCase
	Vaccines       core.VaccineUseCase
	VetVaccines    core.VetVaccineUseCase
	Dewormings     core.VaccineUseCase
	VetDewormings  core.VetVaccineUseCase
	Consultations  core.ConsultationUseCase
	VetConsults    core.VetConsultationUseCase
	History        core.HistoryUseCase
	Tags           core.TagUseCase
	PublicTags     core.PublicTagUseCase
	Notifications  core.NotificationUseCase
	Access         core.AccessUseCase
	Invitations    core.InvitationUseCase
	AccessLimiter  ports.LoginLimiter
	Shared         core.SharedUseCase
	Signup         core.SignupUseCase
	Recovery       *services.PasswordRecoveryService
	SignupEnabled  bool
	SignupSwitch   ports.SignupSwitch
	PasswordPolicy ports.PasswordPolicy
	AccountLimiter ports.LoginLimiter
	PublicBaseURL  string
	VisitorPepper  []byte
}

// newDoseUseCases builds the vaccine service and its deworming twin over the
// same stores. ForKind copies the service, so the vet access goes on first and
// both copies carry it.
func newDoseUseCases(store ports.VaccinePort, pets ports.PetPort, accessPort ports.AccessPort,
	shared ports.SharedPort, loc *time.Location,
) (vaccines, dewormings *services.VaccineService) {
	vaccines = services.NewVaccineService(store, pets, loc).WithVetAccess(accessPort, shared)
	return vaccines, vaccines.ForKind(domain.DoseDeworming)
}

// newHistoryUseCases builds the consultation and history services over their
// stores, with the vet access set before they are handed out (without it every
// vet call is 404 and the owner sees every signed consultation as locked).
func newHistoryUseCases(store ports.ConsultationPort, history ports.HistoryPort, pets ports.PetPort,
	accessPort ports.AccessPort, shared ports.SharedPort, loc *time.Location,
) (*services.ConsultationService, *services.HistoryService) {
	consultations := services.NewConsultationService(store, pets, loc).WithVetAccess(accessPort, shared)
	return consultations, services.NewHistoryService(history, pets, loc).WithVetAccess(accessPort, shared)
}

func registerRoutes(r *gin.Engine, deps routeDeps) {
	controller.NewAuthController(
		deps.Authn,
		deps.Authz,
		deps.Users,
		deps.Tokens,
		r,
		deps.Translate,
		deps.Limiter,
		deps.OriginResolver,
	).WithUnverifiedLogin(deps.Recovery).RunController()
	controller.NewOIDCController(
		deps.OIDC,
		deps.Authz,
		r,
		deps.Translate,
		deps.Limiter,
		deps.OriginResolver,
		deps.OIDCConfig,
		deps.SecureCookie,
	).RunController()
	controller.NewSessionController(deps.Authz, deps.Sessions, deps.Tokens, r, deps.Translate).RunController()
	controller.NewAuditController(deps.Authz, deps.Audits, r, deps.Translate).RunController()
	controller.NewSettingsController(deps.Authz, deps.Settings, deps.SignupEnabled, r, deps.Translate).RunController()
	controller.NewUserController(deps.Authz, deps.Users, r, deps.Translate).RunController()
	controller.NewRoleController(deps.Authz, deps.Roles, r, deps.Translate).RunController()
	controller.NewPetController(deps.Authz, deps.Pets, r, deps.Translate).RunController()
	controller.NewVaccineController(deps.Authz, deps.Vaccines, r).RunController()
	controller.NewVaccineControllerFor(domain.DoseDeworming, deps.Authz, deps.Dewormings, r).RunController()
	controller.NewConsultationController(deps.Authz, deps.Consultations, r).RunController()
	controller.NewHistoryController(deps.Authz, deps.History, r).RunController()
	controller.NewTagController(deps.Authz, deps.Tags, deps.PublicTags, deps.PublicBaseURL, r).RunController()
	controller.NewNotificationController(deps.Authz, deps.Notifications, r).RunController()
	controller.NewTagAdminController(deps.Authz, deps.Tags, deps.PublicBaseURL, r).RunController()
	controller.NewPublicTagController(deps.PublicTags, deps.PublicLimiter, deps.OriginResolver, deps.VisitorPepper, r).RunController()
	controller.NewAccessController(deps.Authz, deps.Access, deps.AccessLimiter, r).RunController()
	controller.NewInvitationController(deps.Invitations, deps.PublicLimiter, deps.OriginResolver, deps.VisitorPepper, r).RunController()
	controller.NewSharedController(deps.Authz, deps.Shared, r).
		WithVaccines(deps.VetVaccines).
		WithDewormings(deps.VetDewormings).
		WithConsultations(deps.VetConsults).
		WithHistory(deps.History).
		RunController()
	controller.NewAccountController(deps.Signup, deps.Recovery, deps.SignupSwitch, deps.AccountLimiter,
		deps.OriginResolver, deps.VisitorPepper, r).WithPasswordPolicy(deps.PasswordPolicy).RunController()
}

// Account job queue: the signup and recovery answers must not take longer
// when an account has work to do (a link, its audit, an email), so that work
// runs in the background.
const (
	accountJobQueue   = 100
	accountJobWorkers = 2
	accountJobTimeout = 30 * time.Second
)

// newAccountJobs returns where the account work after the state lookup runs:
// an Async queue in front of the configured mailer. With the development log
// mailer (never in production: config validation requires Resend or SMTP
// there) it runs inline: there is no network work to hide.
func (a *Application) newAccountJobs() (ports.BackgroundJobs, error) {
	if _, isLog := a.Mailer.(*mailer.Log); isLog {
		return ports.InlineJobs{}, nil
	}
	async, err := mailer.NewAsync(a.Mailer, a.Logger, accountJobQueue, accountJobWorkers, accountJobTimeout)
	if err != nil {
		return nil, fmt.Errorf("account jobs: %w", err)
	}
	a.accountJobs = async
	return async, nil
}

func (a *Application) wireOIDC(
	opts Options,
	users ports.UserPort,
	profiles ports.AccessPort,
	sessions authBaseCore.SessionIssuer,
	auditor audit.Logger,
	sink audit.SecuritySink,
) error {
	cfg := opts.Config.Auth.OIDC
	if !cfg.Enabled {
		return nil
	}
	key, err := cfg.EncryptionKeyBytes()
	if err != nil {
		return err
	}
	box, err := oidccrypto.NewBox(key)
	if err != nil {
		return fmt.Errorf("oidc encryption: %w", err)
	}
	store := oidcstore.New(a.DB)
	providers := make([]ports.OIDCProvider, 0, len(cfg.Providers))
	destinations := make(map[string][]string, len(cfg.Providers))
	for _, providerCfg := range cfg.Providers {
		client, err := oidcclient.New(providerCfg, cfg.HTTPTimeout, nil)
		if err != nil {
			return fmt.Errorf("oidc provider %s: %w", providerCfg.Name, err)
		}
		providers = append(providers, client)
		destinations[strings.ToLower(providerCfg.Name)] = append([]string(nil), providerCfg.AllowedFinalDestinations...)
	}
	validation := secundary.NewValidationService()
	service, err := services.NewOIDCService(
		services.OIDCServiceConfig{
			Enabled:        true,
			TransactionTTL: cfg.TransactionTTL,
			GrantTTL:       cfg.GrantTTL,
		},
		providers,
		destinations,
		store,
		store,
		users,
		box,
		sessions,
		validation,
		audit.FanoutOIDC{Inner: auditor, Sink: sink},
	)
	if err != nil {
		return fmt.Errorf("oidc service: %w", err)
	}
	a.oidcService = service.WithProfiles(profiles)
	if opts.SkipPurger {
		return nil
	}
	purger, err := applifecycle.NewOIDCTransactionPurger(store, applifecycle.OIDCTransactionPurgerConfig{
		Interval:   opts.Config.Auth.SessionPurgeInterval,
		Retention:  opts.Config.Auth.SessionPurgeRetention,
		MaxBatches: opts.Config.Auth.SessionPurgeMaxBatches,
	}, a.Logger)
	if err != nil {
		return fmt.Errorf("oidc purger: %w", err)
	}
	a.oidcPurger = purger
	return nil
}

// NewUserPersistence builds repositories for administrative tools without globals.
func NewUserPersistence(
	db *database.PostgresPgx,
	authCfg appconfig.AuthConfig,
) (ports.UserPort, domain.PasswordBlocklist, error) {
	if db == nil {
		return nil, nil, fmt.Errorf("database is required")
	}
	validation := secundary.NewValidationService()
	users := repositories.NewUserRepository(
		dao.NewUserDao(db),
		dao.NewRoleDao(db),
		dao.NewUserRoleDao(db),
		validation,
		refreshstore.New(db),
	)
	return users, passwordcheck.NewOffline(authCfg.PasswordBlocklist), nil
}

// NewPasswordPolicy reads the minimum password length from the stored
// settings for administrative tools (the first-admin bootstrap), the same
// value the running application applies. Read errors fall back to
// domain.DefaultMinPasswordRunes.
func NewPasswordPolicy(db *database.PostgresPgx) ports.PasswordPolicy {
	// The signup default does not bear on the password minimum.
	return services.NewSettingsService(settingsstore.New(db), nil, false)
}

// dispatcherEnabled reports whether the notification dispatcher must run.
func dispatcherEnabled(opts Options) bool {
	return opts.Config.Notifications.Enabled && !opts.SkipPurger
}
