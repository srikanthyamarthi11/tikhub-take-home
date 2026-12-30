# Shared environment for running the stack locally without Docker.
#
# Go and psql are expected on PATH. If they are not (for example a portable
# toolchain), create scripts\local.ps1 to add them - it is gitignored:
#
#     $env:PATH = "D:\go\bin;D:\pgsql\bin;" + $env:PATH
#
if (Test-Path "$PSScriptRoot\local.ps1") { & "$PSScriptRoot\local.ps1" }

if (-not $env:PGPORT)         { $env:PGPORT = "5433" }
if (-not $env:DATABASE_URL)   { $env:DATABASE_URL = "postgres://marketplace:marketplace@127.0.0.1:$($env:PGPORT)/marketplace?sslmode=disable" }
if (-not $env:SECRET_ENC_KEY) { $env:SECRET_ENC_KEY = "demo-only-32-byte-key-change-me!" }
if (-not $env:MOCKPAY_URL)    { $env:MOCKPAY_URL = "http://localhost:8081" }

# Short delay so settlement is visible in a demo; the real default is 168h.
if (-not $env:SETTLEMENT_DELAY) { $env:SETTLEMENT_DELAY = "5s" }
