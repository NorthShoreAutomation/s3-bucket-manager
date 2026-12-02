package aws

import (
	"context"
	"errors"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// lenientS3 ignores If-Match: every write-type probe succeeds, as a server
// that does not honour conditional requests would answer.
type lenientS3 struct {
	probeS3
	putVersion    *string
	deleteMarker  bool
	deleteVersion *string
}

func (m *lenientS3) PutObject(_ context.Context, p *s3.PutObjectInput, o ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	m.puts = append(m.puts, p)
	return &s3.PutObjectOutput{VersionId: m.putVersion}, nil
}

func (m *lenientS3) DeleteObject(_ context.Context, p *s3.DeleteObjectInput, o ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	m.deletes = append(m.deletes, p)
	return &s3.DeleteObjectOutput{DeleteMarker: sdkaws.Bool(m.deleteMarker), VersionId: m.deleteVersion}, nil
}

func TestUploadProbeSuccessIsAnAnomalyAndCleansUp(t *testing.T) {
	for _, version := range []*string{nil, sdkaws.String("v1")} {
		m := &lenientS3{putVersion: version}
		c := &Client{S3: m}
		allowed, known, err := c.ProbeUpload(context.Background(), "b", "dir/", "")
		if allowed || known || !errors.Is(err, ErrProbeAnomaly) {
			t.Fatalf("allowed=%v known=%v err=%v; want unknown and ErrProbeAnomaly", allowed, known, err)
		}
		if len(m.deletes) != 1 {
			t.Fatalf("expected one cleanup delete, got %d", len(m.deletes))
		}
		d := m.deletes[0]
		if sdkaws.ToString(d.Key) != sdkaws.ToString(m.puts[0].Key) || sdkaws.ToString(d.VersionId) != sdkaws.ToString(version) || d.IfMatch != nil {
			t.Fatalf("cleanup = key %q version %q, want key %q version %q",
				sdkaws.ToString(d.Key), sdkaws.ToString(d.VersionId), sdkaws.ToString(m.puts[0].Key), sdkaws.ToString(version))
		}
		if c.ProbesEnabled() {
			t.Fatal("an anomaly must disable probes for the session")
		}
	}
}

func TestDeleteProbeSuccessIsAnAnomaly(t *testing.T) {
	m := &lenientS3{deleteMarker: true, deleteVersion: sdkaws.String("marker")}
	c := &Client{S3: m}
	allowed, known, err := c.ProbeDelete(context.Background(), "b", "", "")
	if allowed || known || !errors.Is(err, ErrProbeAnomaly) || c.ProbesEnabled() {
		t.Fatalf("allowed=%v known=%v err=%v enabled=%v", allowed, known, err, c.ProbesEnabled())
	}
	if len(m.deletes) != 2 || sdkaws.ToString(m.deletes[1].VersionId) != "marker" || sdkaws.ToString(m.deletes[1].Key) != sdkaws.ToString(m.deletes[0].Key) {
		t.Fatalf("a delete marker left by the probe must be removed: %+v", m.deletes)
	}
}

func TestDisabledProbesSendNothing(t *testing.T) {
	m := &probeS3{}
	c := &Client{S3: m}
	c.DisableProbes()
	ctx := context.Background()
	for name, probe := range map[string]func() (bool, bool, error){
		"download": func() (bool, bool, error) { return c.ProbeDownload(ctx, "b", "k", "") },
		"upload":   func() (bool, bool, error) { return c.ProbeUpload(ctx, "b", "", "") },
		"delete":   func() (bool, bool, error) { return c.ProbeDelete(ctx, "b", "", "") },
	} {
		if _, known, err := probe(); known || !errors.Is(err, ErrProbesDisabled) {
			t.Fatalf("%s: known=%v err=%v", name, known, err)
		}
	}
	if len(m.heads)+len(m.puts)+len(m.deletes) != 0 {
		t.Fatal("disabled probes sent requests")
	}
}

func TestCustomEndpointDisablesProbes(t *testing.T) {
	env := func(vars map[string]string) func(string) string {
		return func(k string) string { return vars[k] }
	}
	if customEndpointConfigured(sdkaws.Config{}, env(nil)) {
		t.Fatal("no endpoint configured")
	}
	for _, v := range []string{"AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_S3"} {
		if !customEndpointConfigured(sdkaws.Config{}, env(map[string]string{v: "http://localhost:9000"})) {
			t.Fatalf("%s not detected", v)
		}
	}
	if !customEndpointConfigured(sdkaws.Config{BaseEndpoint: sdkaws.String("https://minio.example")}, env(nil)) {
		t.Fatal("BaseEndpoint not detected")
	}
}
