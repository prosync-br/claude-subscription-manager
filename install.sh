#!/bin/sh
# Instala o csm (claude-subscription-manager) em ~/.local/bin, da última
# release. O repositório é privado: com o gh logado, baixa por ele; sem o gh,
# tenta o link público da release.
set -eu
REPO="${CSM_REPO:-prosync-br/claude-subscription-manager}"
BIN_DIR="${CSM_BIN_DIR:-$HOME/.local/bin}"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in darwin|linux) ;; *) echo "csm: sistema não suportado: $os" >&2; exit 1 ;; esac
arch=$(uname -m)
case "$arch" in x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; *) echo "csm: arquitetura não suportada: $arch" >&2; exit 1 ;; esac

asset="csm_${os}_${arch}.tar.gz"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Baixando $asset..."
if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
  gh release download --repo "$REPO" --pattern "$asset" --pattern checksums.txt --dir "$tmp"
else
  base="https://github.com/$REPO/releases/latest/download"
  curl -fsSL "$base/$asset" -o "$tmp/$asset"
  curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt"
fi
expected=$(grep " $asset\$" "$tmp/checksums.txt" | awk '{print $1}')
[ -n "$expected" ] || { echo "csm: checksum não encontrado para $asset" >&2; exit 1; }
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$tmp/$asset" | awk '{print $1}')
else
  actual=$(shasum -a 256 "$tmp/$asset" | awk '{print $1}')
fi
[ "$expected" = "$actual" ] || { echo "csm: checksum inválido, instalação abortada" >&2; exit 1; }

tar -xzf "$tmp/$asset" -C "$tmp"
mkdir -p "$BIN_DIR"
install -m 0755 "$tmp/csm" "$BIN_DIR/csm"
echo "csm instalado em $BIN_DIR/csm"
case ":$PATH:" in *":$BIN_DIR:"*) ;; *) echo "Adicione ao PATH: export PATH=\"$BIN_DIR:\$PATH\"" ;; esac
