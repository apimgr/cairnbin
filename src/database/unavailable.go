package database

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/apimgr/cairnbin/src/model"
)

// unavailableDB keeps the server's database dependency non-nil when opening
// or initializing a database fails, allowing health and maintenance routes to
// start while connection probes retry the configured factory.
type unavailableDB struct {
	mu      sync.RWMutex
	db      DB
	err     error
	retry   func() (DB, error)
	retryMu sync.Mutex
}

var _ DB = (*unavailableDB)(nil)
var _ OwnerDB = (*unavailableDB)(nil)
var _ RateLimitDB = (*unavailableDB)(nil)
var _ ServerStateDB = (*unavailableDB)(nil)
var _ OwnerPasteLister = (*unavailableDB)(nil)
var _ ConnectionProbe = (*unavailableDB)(nil)
var _ interface {
	ExportAppSecrets() ([]AppSecretRecord, error)
} = (*unavailableDB)(nil)
var _ interface {
	DeleteExpiredSecurityReports(time.Time) (int64, error)
} = (*unavailableDB)(nil)
var _ interface {
	FreshAppSecret(string, time.Duration) ([]byte, bool)
} = (*unavailableDB)(nil)
var _ TemporaryIPBlockStore = (*unavailableDB)(nil)

func newUnavailableDB(err error, retry func() (DB, error)) DB {
	if err == nil {
		err = fmt.Errorf("database is unavailable")
	}
	return &unavailableDB{err: err, retry: retry}
}

func (u *unavailableDB) active() (DB, error) {
	u.mu.RLock()
	defer u.mu.RUnlock()
	if u.db != nil {
		return u.db, nil
	}
	return nil, u.err
}

func (u *unavailableDB) reconnect() (DB, error) {
	u.retryMu.Lock()
	defer u.retryMu.Unlock()
	if db, err := u.active(); db != nil {
		return db, err
	}
	if u.retry == nil {
		_, err := u.active()
		return nil, err
	}
	db, err := u.retry()
	u.mu.Lock()
	if db != nil {
		u.db = db
	}
	if err != nil {
		u.err = err
	} else if db != nil {
		u.err = nil
	}
	u.mu.Unlock()
	if db == nil && err == nil {
		err = fmt.Errorf("database retry returned no connection")
	}
	return db, err
}

func (u *unavailableDB) use() (DB, error) {
	return u.active()
}

// InsertAuditMirror delegates only to an already active database. Audit writes
// never trigger a reconnect attempt when the database is unavailable.
func (u *unavailableDB) InsertAuditMirror(timestamp int64, level, category, action, actorIP, targetType, targetID, details string, success bool) error {
	db, err := u.active()
	if err != nil {
		return err
	}
	mirror, ok := db.(interface {
		InsertAuditMirror(int64, string, string, string, string, string, string, string, bool) error
	})
	if !ok {
		return fmt.Errorf("database audit mirror is unavailable")
	}
	return mirror.InsertAuditMirror(timestamp, level, category, action, actorIP, targetType, targetID, details, success)
}

func (u *unavailableDB) DeleteAuditMirrorBefore(cutoff time.Time) (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	mirror, ok := db.(interface {
		DeleteAuditMirrorBefore(time.Time) (int64, error)
	})
	if !ok {
		return 0, fmt.Errorf("active database does not support audit mirror retention")
	}
	return mirror.DeleteAuditMirrorBefore(cutoff)
}

func (u *unavailableDB) LoadTemporaryIPBlocks(now time.Time) ([]model.IPBlock, error) {
	db, err := u.reconnect()
	if err != nil {
		return nil, err
	}
	store, ok := db.(TemporaryIPBlockStore)
	if !ok {
		return nil, fmt.Errorf("database temporary IP block storage is unavailable")
	}
	return store.LoadTemporaryIPBlocks(now)
}

func (u *unavailableDB) UpsertTemporaryIPBlock(block model.IPBlock) error {
	db, err := u.reconnect()
	if err != nil {
		return err
	}
	store, ok := db.(TemporaryIPBlockStore)
	if !ok {
		return fmt.Errorf("database temporary IP block storage is unavailable")
	}
	return store.UpsertTemporaryIPBlock(block)
}

func (u *unavailableDB) DeleteTemporaryIPBlock(ip string) error {
	db, err := u.reconnect()
	if err != nil {
		return err
	}
	store, ok := db.(TemporaryIPBlockStore)
	if !ok {
		return fmt.Errorf("database temporary IP block storage is unavailable")
	}
	return store.DeleteTemporaryIPBlock(ip)
}

func (u *unavailableDB) Close() error {
	db, _ := u.active()
	if db == nil {
		return nil
	}
	return db.Close()
}

func (u *unavailableDB) Type() string {
	db, _ := u.active()
	if db != nil {
		return db.Type()
	}
	return "unavailable"
}

func (u *unavailableDB) Ping() error {
	db, err := u.reconnect()
	if err != nil {
		return err
	}
	return db.Ping()
}

func (u *unavailableDB) CheckConnection(ctx context.Context) error {
	db, err := u.reconnect()
	if err != nil {
		return err
	}
	if probe, ok := db.(ConnectionProbe); ok {
		return probe.CheckConnection(ctx)
	}
	return db.Ping()
}

// CheckHealth reconnects if possible and runs the bounded connection probe.
func (u *unavailableDB) CheckHealth(ctx context.Context) error {
	db, err := u.active()
	if err != nil {
		return err
	}
	if probe, ok := db.(ConnectionHealthProbe); ok {
		return probe.CheckHealth(ctx)
	}
	return db.Ping()
}

func (u *unavailableDB) CreatePaste(paste *model.Paste) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.CreatePaste(paste)
}

func (u *unavailableDB) GetPasteByID(id string) (*model.Paste, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	return db.GetPasteByID(id)
}

func (u *unavailableDB) GetPublicPastes(page, limit int) ([]model.PasteListItem, int, error) {
	db, err := u.use()
	if err != nil {
		return nil, 0, err
	}
	return db.GetPublicPastes(page, limit)
}

func (u *unavailableDB) SearchPublicPastes(page, limit int, search, sortBy, order string, pasteType ...string) ([]model.PasteListItem, int, error) {
	db, err := u.use()
	if err != nil {
		return nil, 0, err
	}
	return db.SearchPublicPastes(page, limit, search, sortBy, order, pasteType...)
}

func (u *unavailableDB) IncrementViewsAndCheckBurn(id string) (int, bool, error) {
	db, err := u.use()
	if err != nil {
		return 0, false, err
	}
	return db.IncrementViewsAndCheckBurn(id)
}

func (u *unavailableDB) DeletePaste(id string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.DeletePaste(id)
}

func (u *unavailableDB) DeletePasteByToken(id, deleteTokenHash string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.DeletePasteByToken(id, deleteTokenHash)
}

func (u *unavailableDB) DeleteExpiredPastes() (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	return db.DeleteExpiredPastes()
}

func (u *unavailableDB) DeleteBurnedPastes() (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	return db.DeleteBurnedPastes()
}

func (u *unavailableDB) UpsertSchedulerTask(task *TaskState) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.UpsertSchedulerTask(task)
}

func (u *unavailableDB) GetSchedulerTask(taskID string) (*TaskState, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	return db.GetSchedulerTask(taskID)
}

func (u *unavailableDB) ListSchedulerTasks() ([]*TaskState, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	return db.ListSchedulerTasks()
}

func (u *unavailableDB) UpdateTaskRun(taskID, lockOwner string, lastRun time.Time, status, lastError string, runCount, failCount int64, nextRun time.Time) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.UpdateTaskRun(taskID, lockOwner, lastRun, status, lastError, runCount, failCount, nextRun)
}

func (u *unavailableDB) SetTaskEnabled(taskID string, enabled bool) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.SetTaskEnabled(taskID, enabled)
}

func (u *unavailableDB) TryAcquireSchedulerTaskLock(taskID, lockOwner string, now time.Time, lease time.Duration) (bool, error) {
	db, err := u.use()
	if err != nil {
		return false, err
	}
	locker, ok := db.(interface {
		TryAcquireSchedulerTaskLock(string, string, time.Time, time.Duration) (bool, error)
	})
	if !ok {
		return false, fmt.Errorf("database does not support scheduler task locks")
	}
	return locker.TryAcquireSchedulerTaskLock(taskID, lockOwner, now, lease)
}

func (u *unavailableDB) RecordTaskHistory(history *TaskHistory) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.RecordTaskHistory(history)
}

func (u *unavailableDB) ListTaskHistory(taskID string, limit int) ([]*TaskHistory, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	return db.ListTaskHistory(taskID, limit)
}

func (u *unavailableDB) CreateAPIToken(hash, prefix, resourceType, resourceID string, expiresAt *time.Time) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.CreateAPIToken(hash, prefix, resourceType, resourceID, expiresAt)
}

func (u *unavailableDB) VerifyAPIToken(hash [32]byte, resourceType, resourceID string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.VerifyAPIToken(hash, resourceType, resourceID)
}

func (u *unavailableDB) ValidateAPIToken(hash [32]byte, resourceType string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.ValidateAPIToken(hash, resourceType)
}

func (u *unavailableDB) RevokeAPIToken(prefix, reason string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.RevokeAPIToken(prefix, reason)
}

func (u *unavailableDB) ListAPITokens() ([]*APITokenRecord, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	return db.ListAPITokens()
}

func (u *unavailableDB) GetAPITokenByPrefix(prefix string) (*APITokenRecord, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	return db.GetAPITokenByPrefix(prefix)
}

func (u *unavailableDB) HasAPITokenPrefix(prefix string) (bool, error) {
	db, err := u.use()
	if err != nil {
		return false, err
	}
	return db.HasAPITokenPrefix(prefix)
}

func (u *unavailableDB) DeleteExpiredAPITokens() (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	return db.DeleteExpiredAPITokens()
}

func (u *unavailableDB) FindResourceIDByToken(hash [32]byte, resourceType string) (string, error) {
	db, err := u.use()
	if err != nil {
		return "", err
	}
	return db.FindResourceIDByToken(hash, resourceType)
}

func (u *unavailableDB) EnsureAppSecret(key string) ([]byte, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	return db.EnsureAppSecret(key)
}

func (u *unavailableDB) RotateCookieSigningKeyIfDue(now time.Time, age, grace time.Duration) (bool, error) {
	db, err := u.use()
	if err != nil {
		return false, err
	}
	rotator, ok := db.(interface {
		RotateCookieSigningKeyIfDue(time.Time, time.Duration, time.Duration) (bool, error)
	})
	if !ok {
		return false, fmt.Errorf("cookie key rotation is unsupported by the active database")
	}
	return rotator.RotateCookieSigningKeyIfDue(now, age, grace)
}

func (u *unavailableDB) PreviousAppSecret(key string, now time.Time) ([]byte, bool, error) {
	db, err := u.use()
	if err != nil {
		return nil, false, err
	}
	provider, ok := db.(interface {
		PreviousAppSecret(string, time.Time) ([]byte, bool, error)
	})
	if !ok {
		return nil, false, fmt.Errorf("previous app secrets are unsupported by the active database")
	}
	return provider.PreviousAppSecret(key, now)
}

func (u *unavailableDB) DeleteExpiredPreviousAppSecrets(now time.Time) (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	cleaner, ok := db.(interface {
		DeleteExpiredPreviousAppSecrets(time.Time) (int64, error)
	})
	if !ok {
		return 0, fmt.Errorf("previous app secret cleanup is unsupported by the active database")
	}
	return cleaner.DeleteExpiredPreviousAppSecrets(now)
}

func (u *unavailableDB) CountPastes() (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	return db.CountPastes()
}

func (u *unavailableDB) CreateSecurityReport(report *SecurityReport) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.CreateSecurityReport(report)
}

func (u *unavailableDB) GetSecurityReport(trackingID string) (*SecurityReport, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	return db.GetSecurityReport(trackingID)
}

func (u *unavailableDB) ListSecurityReports(status string) ([]*SecurityReport, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	store, ok := db.(interface {
		ListSecurityReports(string) ([]*SecurityReport, error)
	})
	if !ok {
		return nil, fmt.Errorf("security report listing is unavailable for the configured database")
	}
	return store.ListSecurityReports(status)
}

func (u *unavailableDB) UpdateSecurityReportMetadata(id string, update SecurityReportUpdate) (string, error) {
	db, err := u.use()
	if err != nil {
		return "", err
	}
	store, ok := db.(interface {
		UpdateSecurityReportMetadata(string, SecurityReportUpdate) (string, error)
	})
	if !ok {
		return "", fmt.Errorf("security report updates are unavailable for the configured database")
	}
	return store.UpdateSecurityReportMetadata(id, update)
}

func (u *unavailableDB) UpdateSecurityReportStatus(trackingID, status, comment string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.UpdateSecurityReportStatus(trackingID, status, comment)
}

func (u *unavailableDB) ListDisclosedSecurityReports() ([]*SecurityReport, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	return db.ListDisclosedSecurityReports()
}

func (u *unavailableDB) MarkSecurityReportTokenUsed(trackingID string, at time.Time) (bool, error) {
	db, err := u.use()
	if err != nil {
		return false, err
	}
	return db.MarkSecurityReportTokenUsed(trackingID, at)
}

func (u *unavailableDB) GetSecurityKeypair() (*SecurityKeypair, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	return db.GetSecurityKeypair()
}

func (u *unavailableDB) UpsertSecurityKeypair(keypair *SecurityKeypair) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	return db.UpsertSecurityKeypair(keypair)
}

func (u *unavailableDB) CheckRateLimit(key string, now time.Time, limit int, window time.Duration) (bool, time.Duration, error) {
	db, err := u.use()
	if err != nil {
		return false, 0, err
	}
	store, ok := db.(RateLimitDB)
	if !ok {
		return false, 0, fmt.Errorf("active database does not support rate-limit storage")
	}
	return store.CheckRateLimit(key, now, limit, window)
}

func (u *unavailableDB) RateLimitExceeded(key string, now time.Time, limit int, window time.Duration) (bool, error) {
	db, err := u.use()
	if err != nil {
		return false, err
	}
	store, ok := db.(RateLimitDB)
	if !ok {
		return false, fmt.Errorf("active database does not support rate-limit storage")
	}
	return store.RateLimitExceeded(key, now, limit, window)
}

func (u *unavailableDB) PutServerStateIfAbsent(key, value string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	store, ok := db.(ServerStateDB)
	if !ok {
		return fmt.Errorf("active database does not support persistent server state")
	}
	return store.PutServerStateIfAbsent(key, value)
}

func (u *unavailableDB) GetServerState(key string) (string, bool, error) {
	db, err := u.use()
	if err != nil {
		return "", false, err
	}
	store, ok := db.(ServerStateDB)
	if !ok {
		return "", false, fmt.Errorf("active database does not support persistent server state")
	}
	return store.GetServerState(key)
}

func (u *unavailableDB) SetServerState(key, value string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	store, ok := db.(ServerStateDB)
	if !ok {
		return fmt.Errorf("active database does not support persistent server state")
	}
	return store.SetServerState(key, value)
}

func (u *unavailableDB) ListAllAPITokens() ([]*APITokenRecord, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return nil, fmt.Errorf("active database does not support owner tokens")
	}
	return store.ListAllAPITokens()
}

func (u *unavailableDB) PurgeIdleOwners(days int) (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return 0, fmt.Errorf("active database does not support owner tokens")
	}
	return store.PurgeIdleOwners(days)
}

func (u *unavailableDB) GetOwnerDefaultVisibility(ownerID string) (int, error) {
	db, err := u.use()
	if err != nil {
		return model.VisibilityPublic, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return model.VisibilityPublic, fmt.Errorf("active database does not support owner preferences")
	}
	return store.GetOwnerDefaultVisibility(ownerID)
}

func (u *unavailableDB) SetOwnerDefaultVisibility(ownerID string, visibility int) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return fmt.Errorf("active database does not support owner preferences")
	}
	return store.SetOwnerDefaultVisibility(ownerID, visibility)
}

func (u *unavailableDB) CreatePasteWithPrimaryToken(paste *model.Paste, tokenHash, tokenPrefix, tokenSuffix, tokenEnc string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return fmt.Errorf("active database does not support owner tokens")
	}
	return store.CreatePasteWithPrimaryToken(paste, tokenHash, tokenPrefix, tokenSuffix, tokenEnc)
}

func (u *unavailableDB) CreateOwnerWithPrimaryToken(ownerID, tokenHash, tokenPrefix, tokenSuffix, tokenEnc string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return fmt.Errorf("active database does not support owner tokens")
	}
	return store.CreateOwnerWithPrimaryToken(ownerID, tokenHash, tokenPrefix, tokenSuffix, tokenEnc)
}

func (u *unavailableDB) GetOwnerTokenByHash(tokenHash [32]byte) (*APITokenRecord, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return nil, fmt.Errorf("active database does not support owner tokens")
	}
	return store.GetOwnerTokenByHash(tokenHash)
}

func (u *unavailableDB) GetOwnerTokenByHashReadOnly(tokenHash [32]byte) (*APITokenRecord, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return nil, fmt.Errorf("active database does not support owner tokens")
	}
	return store.GetOwnerTokenByHashReadOnly(tokenHash)
}

func (u *unavailableDB) GetOwnerTokenByID(ownerID string, id int64) (*APITokenRecord, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return nil, fmt.Errorf("active database does not support owner tokens")
	}
	return store.GetOwnerTokenByID(ownerID, id)
}

func (u *unavailableDB) GetOwnerTokenByPublicID(ownerID, publicID string) (*APITokenRecord, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return nil, fmt.Errorf("active database does not support owner tokens")
	}
	return store.GetOwnerTokenByPublicID(ownerID, publicID)
}

func (u *unavailableDB) CreateLinkedToken(ownerID, tokenHash, tokenPrefix, tokenSuffix, name, tokenEnc string, expiresAt *time.Time, maxActive int) (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return 0, fmt.Errorf("active database does not support owner tokens")
	}
	return store.CreateLinkedToken(ownerID, tokenHash, tokenPrefix, tokenSuffix, name, tokenEnc, expiresAt, maxActive)
}

func (u *unavailableDB) CreateLinkedTokenWithScope(ownerID, tokenHash, tokenPrefix, tokenSuffix, name, tokenEnc, scope string, expiresAt *time.Time, maxActive int) (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return 0, fmt.Errorf("active database does not support owner tokens")
	}
	return store.CreateLinkedTokenWithScope(ownerID, tokenHash, tokenPrefix, tokenSuffix, name, tokenEnc, scope, expiresAt, maxActive)
}

func (u *unavailableDB) ListOwnerTokens(ownerID string) ([]*APITokenRecord, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return nil, fmt.Errorf("active database does not support owner tokens")
	}
	return store.ListOwnerTokens(ownerID)
}

func (u *unavailableDB) RotateOwnerToken(ownerID string, id int64, tokenHash, tokenPrefix, tokenSuffix, tokenEnc string) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return fmt.Errorf("active database does not support owner tokens")
	}
	return store.RotateOwnerToken(ownerID, id, tokenHash, tokenPrefix, tokenSuffix, tokenEnc)
}

func (u *unavailableDB) UpdateOwnerToken(ownerID string, id int64, name string, expiresAt *time.Time, maxActive int) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return fmt.Errorf("active database does not support owner tokens")
	}
	return store.UpdateOwnerToken(ownerID, id, name, expiresAt, maxActive)
}

func (u *unavailableDB) RevokeOwnerToken(ownerID string, id int64) error {
	db, err := u.use()
	if err != nil {
		return err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return fmt.Errorf("active database does not support owner tokens")
	}
	return store.RevokeOwnerToken(ownerID, id)
}

func (u *unavailableDB) DeleteOwner(ownerID string) (int64, int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, 0, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return 0, 0, fmt.Errorf("active database does not support owner tokens")
	}
	return store.DeleteOwner(ownerID)
}

func (u *unavailableDB) MergeOwners(sourceOwnerID, targetOwnerID, sourcePrimaryName string, maxActive int) (int64, int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, 0, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return 0, 0, fmt.Errorf("active database does not support owner tokens")
	}
	return store.MergeOwners(sourceOwnerID, targetOwnerID, sourcePrimaryName, maxActive)
}

func (u *unavailableDB) CountOwnerResources(ownerID string) (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return 0, fmt.Errorf("active database does not support owner tokens")
	}
	return store.CountOwnerResources(ownerID)
}

func (u *unavailableDB) ConsumeTokenViewNonce(nonce string, expiresAt time.Time) (bool, error) {
	db, err := u.use()
	if err != nil {
		return false, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return false, fmt.Errorf("active database does not support token view nonces")
	}
	return store.ConsumeTokenViewNonce(nonce, expiresAt)
}

func (u *unavailableDB) DeleteExpiredTokenViewNonces() (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	store, ok := db.(OwnerDB)
	if !ok {
		return 0, fmt.Errorf("active database does not support token view nonces")
	}
	return store.DeleteExpiredTokenViewNonces()
}

func (u *unavailableDB) SearchOwnerPastes(ownerID string, page, limit int, search, sortBy, order string, pasteTypes ...string) ([]model.PasteListItem, int, error) {
	db, err := u.use()
	if err != nil {
		return nil, 0, err
	}
	store, ok := db.(OwnerPasteLister)
	if !ok {
		return nil, 0, fmt.Errorf("active database does not support owner paste listing")
	}
	return store.SearchOwnerPastes(ownerID, page, limit, search, sortBy, order, pasteTypes...)
}

func (u *unavailableDB) SearchRecentPastes(ownerID string, page, limit int, search, sortBy, order string, pasteTypes ...string) ([]model.PasteListItem, int, error) {
	db, err := u.use()
	if err != nil {
		return nil, 0, err
	}
	store, ok := db.(OwnerPasteLister)
	if !ok {
		return nil, 0, fmt.Errorf("active database does not support recent paste listing")
	}
	return store.SearchRecentPastes(ownerID, page, limit, search, sortBy, order, pasteTypes...)
}

func (u *unavailableDB) ExportAppSecrets() ([]AppSecretRecord, error) {
	db, err := u.use()
	if err != nil {
		return nil, err
	}
	store, ok := db.(interface {
		ExportAppSecrets() ([]AppSecretRecord, error)
	})
	if !ok {
		return nil, fmt.Errorf("active database does not support application secret export")
	}
	return store.ExportAppSecrets()
}

func (u *unavailableDB) DeleteExpiredSecurityReports(cutoff time.Time) (int64, error) {
	db, err := u.use()
	if err != nil {
		return 0, err
	}
	store, ok := db.(interface {
		DeleteExpiredSecurityReports(time.Time) (int64, error)
	})
	if !ok {
		return 0, fmt.Errorf("active database does not support security report retention")
	}
	return store.DeleteExpiredSecurityReports(cutoff)
}

func (u *unavailableDB) FreshAppSecret(key string, maxAge time.Duration) ([]byte, bool) {
	db, err := u.use()
	if err != nil {
		return nil, false
	}
	store, ok := db.(interface {
		FreshAppSecret(string, time.Duration) ([]byte, bool)
	})
	if !ok {
		return nil, false
	}
	return store.FreshAppSecret(key, maxAge)
}
