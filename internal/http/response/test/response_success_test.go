package response_test

import (
	"net/http"
	"testing"

	. "gin-boilerplate/internal/http/response"
)

func TestOKWrapsDataWithoutMeta(t *testing.T) {
	c, rec := newContext(t)

	OK(c, map[string]string{"id": "1"})

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	body := decode(t, rec)

	if _, present := body["data"]; !present {
		t.Errorf("body has no data key: %s", rec.Body.String())
	}
	if _, present := body["meta"]; present {
		t.Errorf("meta must be omitted when absent: %s", rec.Body.String())
	}
}

func TestCreatedWrapsDataWithoutMeta(t *testing.T) {
	c, rec := newContext(t)

	Created(c, "addtest")

	if rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusCreated)
	}

	body := decode(t, rec)

	if _, present := body["data"]; !present {
		t.Errorf("body has no data key: %s", rec.Body.String())
	}
	if _, present := body["meta"]; present {
		t.Errorf("meta must be omitted when absent: %s", rec.Body.String())
	}
}

func TestPaginatedIncludesMeta(t *testing.T) {
	c, rec := newContext(t)

	Paginated(c, []string{"a"}, Meta{Page: 1, Size: 20, Total: 1})

	meta, ok := decode(t, rec)["meta"].(map[string]any)
	if !ok {
		t.Fatalf("body has no meta object: %s", rec.Body.String())
	}
	if meta["total"] != float64(1) {
		t.Errorf("meta.total = %v, want 1", meta["total"])
	}
}

func TestNoContentWritesNoBody(t *testing.T) {
	c, rec := newContext(t)

	NoContent(c)

	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusNoContent)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("body = %q, want empty", rec.Body.String())
	}
}
