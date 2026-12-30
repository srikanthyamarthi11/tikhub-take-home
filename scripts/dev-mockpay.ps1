# Starts the fake payment provider on :8081. It delivers callbacks late,
# out of order and duplicated on purpose.
& "$PSScriptRoot\env.ps1"
$env:MOCKPAY_ADDR         = ":8081"
$env:CALLBACK_BASE_URL    = "http://localhost:8080"
$env:CALLBACK_DUPLICATE_RATE = "0.4"
$env:CALLBACK_DELAY_MAX_MS   = "1500"
$env:CALLBACK_FAILURE_RATE   = "0.1"
if (Get-NetTCPConnection -LocalPort 8081 -State Listen -ErrorAction SilentlyContinue) {
    Write-Host ""
    Write-Host "  Port 8081 is already in use - the mockpay is probably running in another tab." -ForegroundColor Yellow
    Write-Host "  Stop that one first (Ctrl-C), or just use it." -ForegroundColor Yellow
    Write-Host ""
    exit 1
}

Set-Location (Split-Path $PSScriptRoot -Parent)
go run ./cmd/mockpay
