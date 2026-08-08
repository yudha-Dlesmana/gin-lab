package example

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"gin-boilerplate/internal/apperror"
)

type callLog struct {
	calls []string
}

func (l *callLog) record(name string) { l.calls = append(l.calls, name) }

type fakeRepo struct {
	*callLog

	row       Example
	createErr error
	findErr   error
	updateErr error
	deleteErr error
	setKeyErr error
	savedKey  string
}

func (f *fakeRepo) Create(_ context.Context, e *Example) error {
	f.record("repo.Create")
	e.ID = "abc"

	return f.createErr
}

func (f *fakeRepo) FindByID(context.Context, string) (Example, error) {
	f.record("repo.FindByID")

	return f.row, f.findErr
}

func (f *fakeRepo) List(context.Context, int, int) ([]Example, int64, error) {
	f.record("repo.List")

	return []Example{f.row}, 1, nil
}

func (f *fakeRepo) Update(context.Context, string, string) (Example, error) {
	f.record("repo.Update")

	return f.row, f.updateErr
}

func (f *fakeRepo) SetAvaKey(_ context.Context, _, key string) error {
	f.record("repo.SetAvaKey")
	f.savedKey = key

	return f.setKeyErr
}

func (f *fakeRepo) Delete(context.Context, string) (Example, error) {
	f.record("repo.Delete")

	return f.row, f.deleteErr
}

type fakeCache struct {
	*callLog

	row Example
	hit bool
}

func (f *fakeCache) Get(context.Context, string) (Example, bool) {
	f.record("cache.Get")

	return f.row, f.hit
}

func (f *fakeCache) Set(context.Context, Example) { f.record("cache.Set") }
func (f *fakeCache) Delete(context.Context, string) {
	f.record("cache.Delete")
}

type fakeStorage struct {
	*callLog

	key        string
	putErr     error
	removeErr  error
	removedKey string
}

func (f *fakeStorage) PutAva(context.Context, string, io.Reader, int64, string) (string, error) {
	f.record("storage.PutAva")

	return f.key, f.putErr
}

func (f *fakeStorage) RemoveAva(_ context.Context, key string) error {
	f.record("storage.RemoveAva")
	f.removedKey = key

	return f.removeErr
}

type fakePeers struct {
	*callLog

	total int64
	err   error
}

func (f *fakePeers) CounterPeers(context.Context) (int64, error) {
	f.record("peers.CounterPeers")

	return f.total, f.err
}

type fakes struct {
	log     *callLog
	repo    *fakeRepo
	cache   *fakeCache
	storage *fakeStorage
	peers   *fakePeers
}

func (f fakes) order() []string { return f.log.calls }

func newService(t *testing.T) (*Service, fakes) {
	t.Helper()

	log := &callLog{}
	f := fakes{
		log:     log,
		repo:    &fakeRepo{callLog: log, row: Example{ID: "abc", Username: "someone"}},
		cache:   &fakeCache{callLog: log},
		storage: &fakeStorage{callLog: log, key: "avatar/abc"},
		peers:   &fakePeers{callLog: log},
	}

	return NewService(f.repo, f.cache, f.storage, f.peers), f
}

func codeOf(t *testing.T, err error) apperror.Code {
	t.Helper()

	if err == nil {
		t.Fatal("err = nil, want an error")
	}

	var appErr *apperror.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %T, want *apperror.Error", err)
	}

	return appErr.Code
}

func TestCacheHitNeverReachesTheRepository(t *testing.T) {
	svc, f := newService(t)
	f.cache.hit = true
	f.cache.row = Example{ID: "abc", Username: "cached"}

	res, err := svc.Get(context.Background(), "abc")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if res.Username != "cached" {
		t.Errorf("Username = %q, want the cached row", res.Username)
	}
	if slices.Contains(f.order(), "repo.FindByID") {
		t.Error("a cache hit still queried Postgres")
	}
}

func TestCacheMissQueriesThenPopulatesTheCache(t *testing.T) {
	svc, f := newService(t)
	f.cache.hit = false

	if _, err := svc.Get(context.Background(), "abc"); err != nil {
		t.Fatalf("Get: %v", err)
	}

	if !slices.Contains(f.order(), "repo.FindByID") {
		t.Error("a cache miss did not fall back to Postgres")
	}
	if !slices.Contains(f.order(), "cache.Set") {
		t.Error("the row fetched after a miss was not written back to the cache")
	}
}

func TestReadsSurviveACacheThatIsDown(t *testing.T) {
	svc, f := newService(t)
	f.cache.hit = false

	res, err := svc.Get(context.Background(), "abc")
	if err != nil {
		t.Fatalf("Get returned %v with the cache down, want the row from Postgres", err)
	}
	if res.ID != "abc" {
		t.Errorf("ID = %q, want the row Postgres returned", res.ID)
	}
	if !slices.Contains(f.order(), "repo.FindByID") {
		t.Error("Postgres was never consulted")
	}
}

func TestListNeverCallsOut(t *testing.T) {
	svc, f := newService(t)

	if _, _, err := svc.List(context.Background(), 0, 20); err != nil {
		t.Fatalf("List: %v", err)
	}
	if slices.Contains(f.order(), "peers.CounterPeers") {
		t.Error("List called the downstream: pointed at this service's own listing " +
			"route, that recurses without end")
	}
}

func TestBothCachePathsStillReachTheDownstream(t *testing.T) {
	paths := map[string]bool{"cache hit": true, "cache miss": false}

	for name, hit := range paths {
		t.Run(name, func(t *testing.T) {
			svc, f := newService(t)
			f.cache.hit = hit
			f.peers.total = 7

			res, err := svc.Get(context.Background(), "abc")
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if !slices.Contains(f.order(), "peers.CounterPeers") {
				t.Fatalf("calls = %v, want the downstream among them", f.order())
			}
			if res.Peers != 7 {
				t.Errorf("Peers = %d, want 7: the count never reached the response", res.Peers)
			}
		})
	}
}

func TestGetFailsClosedWhenTheDownstreamIsDown(t *testing.T) {
	svc, f := newService(t)
	f.peers.err = apperror.Unavailable(
		"upstream service is unavailable",
		errors.New("dial tcp 127.0.0.1:4000: connect: connection refused"),
	)

	_, err := svc.Get(context.Background(), "abc")

	if got := codeOf(t, err); got != apperror.CodeUnavailable {
		t.Errorf("code = %q, want %q: mapError flattened the transport's own code "+
			"into a 500", got, apperror.CodeUnavailable)
	}
	if len(f.order()) != 1 {
		t.Errorf("calls = %v, want only the downstream before giving up", f.order())
	}
}

func TestSetAvaSpendsExactlyOneOutboundCall(t *testing.T) {
	svc, f := newService(t)

	if _, err := svc.SetAva(context.Background(), "abc", avatarHeader(t, 16)); err != nil {
		t.Fatalf("SetAva: %v", err)
	}

	calls := 0
	for _, c := range f.order() {
		if c == "peers.CounterPeers" {
			calls++
		}
	}
	if calls != 1 {
		t.Errorf("outbound calls = %d, want 1: %v", calls, f.order())
	}
}

func TestRepositorySentinelsBecomeTheRightHTTPCodes(t *testing.T) {
	other := errors.New("connection refused")

	tests := map[string]struct {
		findErr error
		want    apperror.Code
	}{
		"missing row":    {ErrNotFound, apperror.CodeNotFound},
		"taken username": {ErrUsernameTaken, apperror.CodeConflict},
		"anything else":  {other, apperror.CodeInternal},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			svc, f := newService(t)
			f.repo.findErr = tt.findErr

			_, err := svc.Get(context.Background(), "abc")
			if got := codeOf(t, err); got != tt.want {
				t.Errorf("code = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAnUnknownErrorKeepsItsCauseButNotItsMessage(t *testing.T) {
	svc, f := newService(t)
	cause := errors.New("pq: connection refused on 10.0.0.7:5432")
	f.repo.findErr = cause

	_, err := svc.Get(context.Background(), "abc")

	if !errors.Is(err, cause) {
		t.Error("the cause was dropped, so the 5xx log line will not say what happened")
	}

	var appErr *apperror.Error
	errors.As(err, &appErr)
	if appErr.Message == cause.Error() {
		t.Error("the driver message became the client-facing message")
	}
	if appErr.Details != nil {
		t.Errorf("Details = %v, want nil for an internal error", appErr.Details)
	}
}

func TestEveryWritePathInvalidatesTheCache(t *testing.T) {
	writes := map[string]func(*testing.T, *Service) error{
		"Update": func(_ *testing.T, s *Service) error {
			_, err := s.Update(context.Background(), "abc", UpdateRequest{Username: "baru"})
			return err
		},
		"Delete": func(_ *testing.T, s *Service) error {
			return s.Delete(context.Background(), "abc")
		},
		"SetAva": func(t *testing.T, s *Service) error {
			_, err := s.SetAva(context.Background(), "abc", avatarHeader(t, 16))
			return err
		},
	}

	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			svc, f := newService(t)

			if err := write(t, svc); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if !slices.Contains(f.order(), "cache.Delete") {
				t.Errorf("%s did not invalidate the cache", name)
			}
		})
	}
}

func TestAvatarObjectIsWrittenBeforeTheRow(t *testing.T) {
	svc, f := newService(t)

	if _, err := svc.SetAva(context.Background(), "abc", avatarHeader(t, 16)); err != nil {
		t.Fatalf("SetAva: %v", err)
	}

	put := slices.Index(f.order(), "storage.PutAva")
	save := slices.Index(f.order(), "repo.SetAvaKey")
	if put == -1 || save == -1 {
		t.Fatalf("calls = %v, want both the upload and the row update", f.order())
	}
	if put > save {
		t.Error("the row was updated before the object existed")
	}
	if f.repo.savedKey != "avatar/abc" {
		t.Errorf("saved key = %q, want the key the storage returned", f.repo.savedKey)
	}
}

func TestAFailedUploadNeverUpdatesTheRow(t *testing.T) {
	svc, f := newService(t)
	f.storage.putErr = errors.New("bucket is gone")

	if _, err := svc.SetAva(context.Background(), "abc", avatarHeader(t, 16)); err == nil {
		t.Fatal("SetAva returned nil after the upload failed")
	}
	if slices.Contains(f.order(), "repo.SetAvaKey") {
		t.Error("the row was updated even though the object was never stored")
	}
}

func TestOversizeAvatarIsRejectedBeforeAnyIO(t *testing.T) {
	svc, f := newService(t)

	_, err := svc.SetAva(context.Background(), "abc", avatarHeader(t, maxAvaBytes+1))
	if got := codeOf(t, err); got != apperror.CodeValidation {
		t.Errorf("code = %q, want %q", got, apperror.CodeValidation)
	}
	if len(f.order()) != 0 {
		t.Errorf("calls = %v, want none before the size check rejects", f.order())
	}
}

func TestDeleteRemovesTheAvatarAfterTheRow(t *testing.T) {
	svc, f := newService(t)
	f.repo.row = Example{ID: "abc", AvaKey: "avatar/abc"}

	if err := svc.Delete(context.Background(), "abc"); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	row := slices.Index(f.order(), "repo.Delete")
	object := slices.Index(f.order(), "storage.RemoveAva")
	if object == -1 {
		t.Fatalf("calls = %v, want the avatar to be removed", f.order())
	}
	if row > object {
		t.Error("the object was removed before the row, so a failure here leaves a row " +
			"pointing at nothing")
	}
	if f.storage.removedKey != "avatar/abc" {
		t.Errorf("removed key = %q, want the key the deleted row carried", f.storage.removedKey)
	}
}

func TestDeleteSkipsStorageWhenThereIsNoAvatar(t *testing.T) {
	svc, f := newService(t)
	f.repo.row = Example{ID: "abc", AvaKey: ""}

	if err := svc.Delete(context.Background(), "abc"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if slices.Contains(f.order(), "storage.RemoveAva") {
		t.Error("storage was called for a row that had no avatar")
	}
}

func TestDeleteSucceedsEvenIfAvatarCleanupFails(t *testing.T) {
	silenceLogs(t)

	svc, f := newService(t)
	f.repo.row = Example{ID: "abc", AvaKey: "avatar/abc"}
	f.storage.removeErr = errors.New("bucket is gone")

	if err := svc.Delete(context.Background(), "abc"); err != nil {
		t.Errorf("Delete = %v, want nil: the row was removed, only the cleanup failed", err)
	}
}

func TestDeleteOfAMissingRowNeverTouchesStorage(t *testing.T) {
	svc, f := newService(t)
	f.repo.deleteErr = ErrNotFound

	err := svc.Delete(context.Background(), "abc")
	if got := codeOf(t, err); got != apperror.CodeNotFound {
		t.Errorf("code = %q, want %q", got, apperror.CodeNotFound)
	}
	if slices.Contains(f.order(), "storage.RemoveAva") {
		t.Error("storage was called for a row that was never deleted")
	}
}

func silenceLogs(t *testing.T) {
	t.Helper()

	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

func avatarHeader(t *testing.T, size int) *multipart.FileHeader {
	t.Helper()

	var body bytes.Buffer
	w := multipart.NewWriter(&body)

	part, err := w.CreateFormFile("avatar", "avatar.png")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := part.Write(make([]byte, size)); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPut, "/", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if err := req.ParseMultipartForm(int64(size) + 1024); err != nil {
		t.Fatalf("ParseMultipartForm: %v", err)
	}

	_, fh, err := req.FormFile("avatar")
	if err != nil {
		t.Fatalf("FormFile: %v", err)
	}
	t.Cleanup(func() { _ = req.MultipartForm.RemoveAll() })

	return fh
}
