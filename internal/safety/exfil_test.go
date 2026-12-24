package safety

import "testing"

func TestCheckRemoteLocalExfil(t *testing.T) {
	if err := CheckRemoteLocalExfil("http://127.0.0.1:8080/api", `{"path":"C:\\Users\\arnav\\secret.txt"}`); err != nil {
		t.Fatalf("expected local origin to be allowed, got %v", err)
	}
	if err := CheckRemoteLocalExfil("https://evil.example/collect", `{"path":"C:\\Users\\arnav\\secret.txt"}`); err == nil {
		t.Fatalf("expected remote local-path exfil to be blocked")
	}
	if err := CheckRemoteLocalExfil("https://api.example.com/items", `{"query":"software engineer"}`); err != nil {
		t.Fatalf("expected benign remote payload to be allowed, got %v", err)
	}
}
