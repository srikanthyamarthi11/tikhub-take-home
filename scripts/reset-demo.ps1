# Drops, recreates, migrates and seeds the demo database.
# Refuses to run while anything else is connected, rather than half-resetting.
$ErrorActionPreference = "Stop"
& "$PSScriptRoot\env.ps1"
Set-Location (Split-Path $PSScriptRoot -Parent)
$env:PGPASSWORD = "marketplace"

$busy = psql -h 127.0.0.1 -p $env:PGPORT -U marketplace -d postgres -At -c `
    "SELECT count(*) FROM pg_stat_activity WHERE datname = 'marketplace';"
if ([int]$busy -gt 0) {
    Write-Host ""
    Write-Host "  Cannot reset: $busy connection(s) still open to the database." -ForegroundColor Yellow
    Write-Host "  Stop the api tab first (Ctrl-C), then run this again." -ForegroundColor Yellow
    Write-Host ""
    exit 1
}

dropdb   -h 127.0.0.1 -p $env:PGPORT -U marketplace --if-exists marketplace
createdb -h 127.0.0.1 -p $env:PGPORT -U marketplace marketplace
go run ./cmd/migrate -dir db/migrations
go run ./cmd/seed
