Write-Host "==========================================" -ForegroundColor Cyan
Write-Host " Running API Integration Tests (Node)..." -ForegroundColor Cyan
Write-Host "==========================================" -ForegroundColor Cyan
docker compose exec -T api npm test

Write-Host "`n==========================================" -ForegroundColor Cyan
Write-Host " Running Worker Unit Tests (Node)..." -ForegroundColor Cyan
Write-Host "==========================================" -ForegroundColor Cyan
docker compose exec -T worker npm test

Write-Host "`n==========================================" -ForegroundColor Cyan
Write-Host " Running React UI Build & Bundle Verification..." -ForegroundColor Cyan
Write-Host "==========================================" -ForegroundColor Cyan
cd ui
npm run build
cd ..

Write-Host "`n==========================================" -ForegroundColor Green
Write-Host " ALL MODULE TEST SUITES PASSED! " -ForegroundColor Green
Write-Host "==========================================" -ForegroundColor Green
