package infra_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"gin-boilerplate/internal/config"

	. "gin-boilerplate/internal/infra"
)

// The handler has to answer the ?location probe with a LocationConstraint before anything else:
// without it MakeBucket fails while parsing an empty body and the error arrives as "EOF" rather
// than the S3 code, which leaves this test red for the wrong reason.
func raceLosingS3(t *testing.T, code string) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("location") {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>` +
				`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))

			return
		}

		switch r.Method {
		case http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error>` +
				`<Code>` + code + `</Code><Message>bucket is already there</Message>` +
				`<BucketName>boilerplate</BucketName></Error>`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)

	return srv.Listener.Addr().String()
}

func startAgainst(t *testing.T, endpoint string) error {
	t.Helper()

	_, err := NewMinio(context.Background(), config.MinioConfig{
		Endpoint:  endpoint,
		AccessKey: "key",
		SecretKey: config.Secret("secret"),
		Bucket:    "boilerplate",
		UseSSL:    "false",
	})

	return err
}

func TestAReplicaThatLosesTheBucketRaceStillStarts(t *testing.T) {
	for _, code := range []string{"BucketAlreadyOwnedByYou", "BucketAlreadyExists"} {
		t.Run(code, func(t *testing.T) {
			if err := startAgainst(t, raceLosingS3(t, code)); err != nil {
				t.Errorf("startup failed with %s: %v\n"+
					"Two replicas starting against a fresh bucket both see BucketExists false and "+
					"both call MakeBucket; the loser is told the bucket is already there. Treating "+
					"that as fatal exits the process, so the first deploy of a new environment "+
					"CrashLoopBackOffs one replica for no reason and recovers on the next restart, "+
					"which reads like a real failure while nothing is wrong", code, err)
			}
		})
	}
}

func TestAMakeBucketFailureThatIsNotARaceStillStopsStartup(t *testing.T) {
	err := startAgainst(t, raceLosingS3(t, "AccessDenied"))
	if err == nil {
		t.Error("startup succeeded while MakeBucket was refused with AccessDenied: the tolerance " +
			"for a lost race has widened into ignoring every bucket error, so a pod with no rights " +
			"to its own bucket now goes Ready and fails on the first upload instead")
	}
}
