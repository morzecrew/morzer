package s3

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target/blob"
	"github.com/morzecrew/morzer/internal/ports"
)

// A batch delete's answers, which MinIO in the docker suite gives only for a
// policy it can be configured with: a key refused among keys removed, a
// failure that is no refusal, and an endpoint with no DeleteObjects at all.

// deleteServer answers DeleteObjects by refusing the keys in codes with their
// code and removing the rest, or with status for the whole request when set,
// and a single DELETE with 204. It records the requests it was sent.
type deleteServer struct {
	codes  map[string]string
	status int

	mu       sync.Mutex
	requests []string
}

func (d *deleteServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.requests = append(d.requests, r.Method+" "+r.URL.Path)
	d.mu.Unlock()
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if d.status != 0 {
		w.WriteHeader(d.status)
		_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code><Message>no</Message></Error>",
			strings.ReplaceAll(http.StatusText(d.status), " ", ""))
		return
	}
	var asked struct {
		Objects []struct{ Key string } `xml:"Object"`
	}
	if err := xml.NewDecoder(r.Body).Decode(&asked); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var out strings.Builder
	out.WriteString("<DeleteResult>")
	for _, o := range asked.Objects {
		if code, ok := d.codes[o.Key]; ok {
			fmt.Fprintf(&out, "<Error><Key>%s</Key><Code>%s</Code><Message>no</Message></Error>", o.Key, code)
		} else {
			fmt.Fprintf(&out, "<Deleted><Key>%s</Key></Deleted>", o.Key)
		}
	}
	out.WriteString("</DeleteResult>")
	_, _ = w.Write([]byte(out.String()))
}

func (d *deleteServer) sent() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.requests...)
}

func deleteStore(t *testing.T, d *deleteServer) *bucketStore {
	t.Helper()
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	client, err := minio.New(strings.TrimPrefix(srv.URL, "http://"), &minio.Options{
		Creds:  credentials.NewStaticV4("id", "secret", ""),
		Region: "us-east-1",
	})
	require.NoError(t, err)
	ref := ports.TargetRef{Scheme: "s3", Path: "/bucket", URL: "s3://bucket/offsite"}
	return &bucketStore{client: client, bucket: "bucket", prefix: "offsite", ref: ref, target: New()}
}

var batch = []string{"attestations/1.json.minisig", "attestations/1.json", "attestations/2.json"}

// TestABatchDeleteNamesTheFirstKeyRefused. One request carries every key; the
// count stops at the first key the store refused, whatever it removed after
// it, and the refusal reads as one.
func TestABatchDeleteNamesTheFirstKeyRefused(t *testing.T) {
	d := &deleteServer{codes: map[string]string{"offsite/attestations/1.json": "AccessDenied"}}
	n, err := blob.DeleteObjects(context.Background(), deleteStore(t, d), batch)
	require.Error(t, err)
	assert.Equal(t, 1, n, "the count does not name the refused key")
	assert.ErrorIs(t, err, fs.ErrPermission, "a refused delete does not read as a refusal")
	assert.Equal(t, []string{"POST /bucket/"}, d.sent(), "the keys did not go in one request")
}

// TestABatchDeleteThatFailsUnrefusedIsNoRefusal. A key the store failed for
// any other reason is not blamed on a policy.
func TestABatchDeleteThatFailsUnrefusedIsNoRefusal(t *testing.T) {
	d := &deleteServer{codes: map[string]string{"offsite/attestations/1.json.minisig": "InternalError"}}
	n, err := blob.DeleteObjects(context.Background(), deleteStore(t, d), batch)
	require.Error(t, err)
	assert.Zero(t, n)
	assert.NotErrorIs(t, err, fs.ErrPermission)
}

// TestAStoreWithNoBatchDeleteRemovesOneByOne. An endpoint answering
// NotImplemented has its keys removed by single deletes, in order.
func TestAStoreWithNoBatchDeleteRemovesOneByOne(t *testing.T) {
	d := &deleteServer{status: http.StatusNotImplemented}
	s := deleteStore(t, d)
	_, err := s.DeleteBatch(context.Background(), batch)
	require.True(t, errors.Is(err, errors.ErrUnsupported), "NotImplemented was not reported unsupported: %v", err)

	n, err := blob.DeleteObjects(context.Background(), s, batch)
	require.NoError(t, err)
	assert.Equal(t, len(batch), n)
	sent := d.sent()
	require.Len(t, sent, 5)
	assert.Equal(t, []string{
		"DELETE /bucket/offsite/attestations/1.json.minisig",
		"DELETE /bucket/offsite/attestations/1.json",
		"DELETE /bucket/offsite/attestations/2.json",
	}, sent[2:])
}

// TestAGCSEndpointDeletesOneByOne. The SDK's single deletes on GCS report
// nothing for a key already absent, which a batch would read as a key not
// removed, so GCS is left to blob's one-by-one loop before any request.
func TestAGCSEndpointDeletesOneByOne(t *testing.T) {
	client, err := minio.New("storage.googleapis.com", &minio.Options{
		Creds:  credentials.NewStaticV4("id", "secret", ""),
		Secure: true,
		Region: "us-east-1",
	})
	require.NoError(t, err)
	s := &bucketStore{client: client, bucket: "bucket", ref: ports.TargetRef{Scheme: "s3", Path: "/bucket"}, target: New()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = s.DeleteBatch(ctx, batch)
	assert.ErrorIs(t, err, errors.ErrUnsupported)
}
