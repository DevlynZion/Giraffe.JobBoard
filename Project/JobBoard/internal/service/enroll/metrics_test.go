package enroll

import (
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
)

func TestOnlySuccessfulEnrollmentsAreCounted(t *testing.T) {
	f := newFixture(t)
	f.svc.Metrics = metrics.NewRegistry(nil)
	issued := f.create("GJ", Options{})
	if _, err := f.enroll(Request{Secret: "jbe_NOPE", Folder: "a"}); err == nil {
		t.Fatal("a wrong credential enrolled")
	}
	f.mustEnroll(Request{Secret: issued.Secret, Folder: "a"})
	if n := f.svc.Metrics.Counts().Enrollments; n != 1 {
		t.Errorf("enrollments = %d, want 1", n)
	}
}
