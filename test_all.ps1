Write-Host "==========================================" -ForegroundColor Cyan
Write-Host " Running Go Unit & Concurrency Tests..." -ForegroundColor Cyan
Write-Host "==========================================" -ForegroundColor Cyan
if (Get-Command go -ErrorAction SilentlyContinue) {
    if (Get-Command gcc -ErrorAction SilentlyContinue) {
        go test -race -v ./...
    } else {
        Write-Host "gcc not found on Windows PATH; running go test -v ./... (Linux CI runs -race)" -ForegroundColor Yellow
        go test -v ./...
    }
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} else {
    Write-Host "Local 'go' not found on PATH; testing via Docker..." -ForegroundColor Yellow
    docker run --rm -v "${PWD}:/src" -w /src golang:1.24-alpine sh -c "CGO_ENABLED=1 apk add --no-cache gcc musl-dev >/dev/null && go test -race -v ./..."
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

Write-Host "`n==========================================" -ForegroundColor Cyan
Write-Host " Running React UI Build Verification..." -ForegroundColor Cyan
Write-Host "==========================================" -ForegroundColor Cyan
Push-Location ui
npm run build
$uiExit = $LASTEXITCODE
Pop-Location
if ($uiExit -ne 0) { exit $uiExit }

Write-Host "`n==========================================" -ForegroundColor Green
Write-Host " ALL VERIFICATION SUITES PASSED! " -ForegroundColor Green
Write-Host "==========================================" -ForegroundColor Green
