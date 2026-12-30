# Starts the API on :8080.
& "$PSScriptRoot\env.ps1"
$env:API_ADDR = ":8080"
if (Get-NetTCPConnection -LocalPort 8080 -State Listen -ErrorAction SilentlyContinue) {
    Write-Host ""
    Write-Host "  Port 8080 is already in use - the api is probably running in another tab." -ForegroundColor Yellow
    Write-Host "  Stop that one first (Ctrl-C), or just use it." -ForegroundColor Yellow
    Write-Host ""
    exit 1
}

Set-Location (Split-Path $PSScriptRoot -Parent)
go run ./cmd/api
