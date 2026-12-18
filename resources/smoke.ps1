$ErrorActionPreference = 'Stop'
$base = 'http://127.0.0.1:18087'
$app = Start-Process "$PSScriptRoot/../dist/AUDN-Bugs-Fixer-x64.exe" -PassThru
try {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    do {
        $app.Refresh()
        if ($app.HasExited) { throw "Window exited with $($app.ExitCode)" }
        Write-Host "Window '$($app.MainWindowTitle)' at $($clock.ElapsedMilliseconds) ms"
        try { $health = Invoke-RestMethod "$base/health" -TimeoutSec 1 } catch { $health = $null }
        if ($health.mode -eq 'all' -and $app.MainWindowTitle -eq 'AUDN Bugs Fixer') { break }
        if ($clock.Elapsed.TotalSeconds -gt 15) { throw 'Desktop app failed to start' }
        Start-Sleep -Milliseconds 250
    } while ($true)
    $state = Invoke-RestMethod "$base/api/session" -Headers @{'X-Warlock'='dashboard'}
    if ($state.requests -ne 0) { throw 'Unexpected request on startup' }
    $page = Invoke-WebRequest $base
    if (!$page.Content.Contains('id="liveOutput"')) { throw 'Dashboard missing' }
    Write-Host "WebView2 window and dashboard ready after $($clock.ElapsedMilliseconds) ms"
} finally {
    if (!$app.HasExited) { Stop-Process -Id $app.Id -Force }
}
