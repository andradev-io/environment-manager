# Sourced after setup.sh: a few profiles for the TUI demo.
envmgr set dev API_URL https://api.dev.example.com >/dev/null 2>&1
envmgr set dev API_TOKEN dev-token-123 >/dev/null 2>&1
envmgr set dev GCP_PROJECT acme-dev >/dev/null 2>&1
envmgr set local API_URL http://localhost:8080 >/dev/null 2>&1
envmgr set local DEBUG 1 >/dev/null 2>&1
envmgr set staging API_URL https://api.staging.example.com >/dev/null 2>&1
envmgr set staging GCP_PROJECT acme-staging >/dev/null 2>&1
envmgr profile hosts add dev 10.0.0.5 api.dev.local >/dev/null 2>&1
