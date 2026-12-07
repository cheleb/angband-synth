//go:build e2e

package e2e

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Java's trust (T97): Java ignores SSL_CERT_FILE, so agents get the same bundle as PKCS12 (trust-manager's ca.p12)
// and JAVA_TOOL_OPTIONS naming it. A JDK pod, built like an agent, checks it with two small Java programs.

// javaProgs are written to /tmp: Probe connects (exit 0, or the exception), Store prints the SHA-256 of every
// certificate in a trust store, one a line.
const javaProgs = `mkdir -p /tmp/j && cat > /tmp/j/Probe.java <<'JAVA'
public class Probe {
  public static void main(String[] a) throws Exception {
    var c = (javax.net.ssl.HttpsURLConnection) java.net.URI.create(a[0]).toURL().openConnection();
    c.setConnectTimeout(15000); c.setReadTimeout(15000); c.connect(); System.out.println(c.getResponseCode()); c.disconnect();
  }
}
JAVA
cat > /tmp/j/Store.java <<'JAVA'
public class Store {
  public static void main(String[] a) throws Exception {
    var ks = java.security.KeyStore.getInstance("PKCS12");
    try (var in = new java.io.FileInputStream(a[0])) { ks.load(in, null); }
    var md = java.security.MessageDigest.getInstance("SHA-256");
    for (var e = ks.aliases(); e.hasMoreElements(); ) System.out.println(java.util.HexFormat.of().formatHex(md.digest(ks.getCertificate(e.nextElement()).getEncoded())));
  }
}
JAVA
`

func TestJavaTrust(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: the JDK image is loaded into kind by setup.sh")
	}
	pod := E.agent(t, "agent-java", "spike-1", agentOpts{image: "angband-e2e-jdk:e2e"})
	t.Cleanup(func() { E.deletePod(t, pod) })
	if r := E.sh(t, pod, javaProgs); r.exit != 0 {
		t.Fatalf("writing the programs: %+v", r)
	}
	java := func(t *testing.T, env, prog string, args ...string) result {
		t.Helper()
		return E.sh(t, pod, env+" java -Xshare:off /tmp/j/"+prog+".java "+strings.Join(args, " ")+" 2>&1")
	}

	t.Run("T97a a JVM in an agent trusts the gateway", func(t *testing.T) {
		if r := java(t, "", "Probe", "https://httpbin.org/get"); r.exit != 0 || !strings.Contains(r.stdout, "200") {
			t.Fatalf("exit %d: %s", r.exit, trunc(r.stdout, 400))
		}
	})
	t.Run("T97b without the setting, the JDK's own public CAs don't", func(t *testing.T) {
		r := java(t, "JAVA_TOOL_OPTIONS=", "Probe", "https://httpbin.org/get")
		if r.exit == 0 || !strings.Contains(r.stdout, "PKIX path building failed") {
			t.Fatalf("exit %d: %s", r.exit, trunc(r.stdout, 400))
		}
	})

	// The PKCS12 bundle holds exactly the PEM bundle's certificates, and follows it: a CA added in the trust
	// namespace (what a rotation does) reaches the pod's ca.p12, then leaves it.
	inPod := func(t *testing.T) []string {
		r := java(t, "", "Store", "/etc/angband/ca.p12")
		if r.exit != 0 {
			t.Fatalf("Store: %s", trunc(r.stdout, 400))
		}
		var l []string
		for _, s := range strings.Fields(r.stdout) {
			if len(s) == 64 && !strings.ContainsAny(s, "ghijklmnopqrstuvwxyz:") {
				l = append(l, s)
			}
		}
		slices.Sort(l)
		return l
	}
	pemBundle := func(t *testing.T) []string {
		cm, err := E.kc.CoreV1().ConfigMaps(E.ns).Get(bg(t), "angband-ca", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var l []string
		rest := []byte(cm.Data["ca.crt"])
		for {
			var b *pem.Block
			if b, rest = pem.Decode(rest); b == nil {
				break
			}
			sum := sha256.Sum256(b.Bytes)
			l = append(l, hex.EncodeToString(sum[:]))
		}
		slices.Sort(l)
		return l
	}
	t.Run("T97c ca.p12 holds what ca.crt holds", func(t *testing.T) {
		if p, c := inPod(t), pemBundle(t); len(c) == 0 || !slices.Equal(p, c) {
			t.Fatalf("ca.p12 %v, ca.crt %v", p, c)
		}
	})
	t.Run("T97d a new CA reaches ca.p12, and a JVM started after it", func(t *testing.T) {
		before := inPod(t)
		fp := extraCA(t)
		with := append(slices.Clone(before), fp)
		slices.Sort(with)
		var got []string
		if !eventually(3*time.Minute, 5*time.Second, func() bool { got = inPod(t); return slices.Equal(got, with) }) {
			t.Fatalf("the pod's ca.p12 after a CA was added: %v, want %v", got, with)
		}
		if c := pemBundle(t); !slices.Equal(c, with) {
			t.Errorf("ca.crt %v, want %v", c, with)
		}
		// The gateway still signs with the current CA: the JVM, holding both, still connects.
		if r := java(t, "", "Probe", "https://httpbin.org/get"); r.exit != 0 {
			t.Errorf("with two CAs: %s", trunc(r.stdout, 300))
		}
	})
}

// extraCA adds a made-up CA to the agents' bundle, as a rotation's new CA is added (a Secret labelled
// angband.io/trusted-ca in the trust namespace), until the test ends. It returns its SHA-256.
func extraCA(t *testing.T) string {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "angband-e2e extra CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "angband-e2e-extra-ca", Namespace: "cert-manager",
		Labels: map[string]string{"angband.io/trusted-ca": "true"}},
		Type: corev1.SecretTypeOpaque, Data: map[string][]byte{"tls.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}}
	secrets := E.kc.CoreV1().Secrets("cert-manager")
	_ = secrets.Delete(bg(t), s.Name, metav1.DeleteOptions{})
	if _, err := secrets.Create(bg(t), s, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secrets.Delete(bg(t), s.Name, metav1.DeleteOptions{}) })
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}
