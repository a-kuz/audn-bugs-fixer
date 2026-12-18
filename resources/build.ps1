param([ValidateSet("amd64", "arm64")] [string] $Arch = "amd64")
$ErrorActionPreference = 'Stop'
Push-Location "$PSScriptRoot/.."
$osBefore = $env:GOOS
$archBefore = $env:GOARCH
$cgoBefore = $env:CGO_ENABLED
try {
    go run github.com/akavel/rsrc@v0.10.2 -manifest resources/app.manifest -ico resources/app.ico -arch $Arch
    if ($LASTEXITCODE) { throw 'Resource build failed' }
    $env:GOOS = 'windows'
    $env:GOARCH = $Arch
    $env:CGO_ENABLED = '0'
    $suffix = if ($Arch -eq 'amd64') { 'x64' } else { 'arm64' }
    New-Item -ItemType Directory -Force dist | Out-Null
    go build -trimpath -buildvcs=false -ldflags '-s -w -H=windowsgui' -o "dist/AUDN-Bugs-Fixer-$suffix.exe" .
    if ($LASTEXITCODE) { throw 'Build failed' }
} finally {
    $env:GOOS = $osBefore
    $env:GOARCH = $archBefore
    $env:CGO_ENABLED = $cgoBefore
    Pop-Location
}
