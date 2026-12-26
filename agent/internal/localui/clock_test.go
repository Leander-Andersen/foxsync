package localui

import (
	"crypto/tls"
	"crypto/x509"
	"net/url"
	"strings"
	"testing"
)

// A computer with a wrong date is told so, not shown the TLS library's words.
func TestMapErrWrongClock(t *testing.T) {
	err := &url.Error{Op: "Get", URL: "https://example.org", Err: &tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: x509.Expired}}}
	_, e := mapErr(err)
	if e.Code != "clock" || !strings.Contains(e.Message, "date and time") || strings.Contains(e.Message, "x509") {
		t.Fatalf("%+v", e)
	}
}
