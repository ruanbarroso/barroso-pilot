//go:build linux

package atualizacao

func assetNome(arch string) string {
	switch arch {
	case "amd64":
		return "barroso-pilot-linux-amd64"
	case "arm64":
		return "barroso-pilot-linux-arm64"
	default:
		return ""
	}
}

func updateTempPattern() string { return "pilot-update-*" }
