package ssl2

import (
	"bytes"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCertificateWorkaroundOIDs(t *testing.T) {
	certDER, _, err := GenerateCertificate("fesl.ea.com")
	require.NoError(t, err)
	var cert struct {
		TBS struct {
			Raw       asn1.RawContent
			Version   int `asn1:"optional,explicit,default:0,tag:0"`
			Serial    *big.Int
			SigAlg    pkix.AlgorithmIdentifier
			Issuer    asn1.RawValue
			Validity  struct{ NotBefore, NotAfter asn1.RawValue }
			Subject   asn1.RawValue
			PublicKey struct {
				Algorithm pkix.AlgorithmIdentifier
				Key       asn1.BitString
			}
		}
		SigAlg pkix.AlgorithmIdentifier
		Sig    asn1.BitString
	}
	_, err = asn1.Unmarshal(certDER, &cert)
	require.NoError(t, err)
	// Each OID and date is checked independently so one failure shows the rest.
	for _, check := range []struct {
		field string
		got   asn1.ObjectIdentifier
		want  []byte
	}{
		{"inner signature", cert.TBS.SigAlg.Algorithm, oidMD5WithRSA},
		{"outer signature", cert.SigAlg.Algorithm, oidRSAEncryption},
		{"public key", cert.TBS.PublicKey.Algorithm.Algorithm, oidRSAEncryption},
	} {
		der, err := asn1.Marshal(check.got)
		assert.True(t, err == nil && bytes.Equal(der[2:], check.want), "%s OID = %v", check.field, check.got)
	}
	// Both validity dates must stay ASN.1 UTCTime (tag 23) for the client.
	for _, v := range []asn1.RawValue{cert.TBS.Validity.NotBefore, cert.TBS.Validity.NotAfter} {
		assert.Equal(t, asn1.TagUTCTime, v.Tag, "validity tag = %d, want UTCTime", v.Tag)
	}
}
