$ErrorActionPreference = 'Stop'

$moduleDir = $PSScriptRoot
$repoRoot = (Resolve-Path (Join-Path $moduleDir '..\..')).Path

function Get-GitValue([string[]]$GitArgs, [string]$Fallback) {
    $value = & git -C $moduleDir @GitArgs 2>$null
    if ($LASTEXITCODE -ne 0 -or -not $value) { return $Fallback }
    return ($value | Select-Object -First 1).Trim()
}

$goos = if ($env:GOOS) { $env:GOOS } else { (& go env GOOS).Trim() }
$goarch = if ($env:GOARCH) { $env:GOARCH } else { (& go env GOARCH).Trim() }
$version = if ($env:VERSION) { $env:VERSION } else { Get-GitValue @('describe', '--tags', '--always', '--dirty') 'dev' }
$commit = Get-GitValue @('rev-parse', 'HEAD') 'unknown'
$date = Get-GitValue @('log', '-1', '--format=%cI') 'unknown'

$exe = if ($goos -eq 'windows') { '.exe' } else { '' }
$out = Join-Path $repoRoot "Build/JobBoard/${goos}_${goarch}/jobboard$exe"

$saved = @{ CGO_ENABLED = $env:CGO_ENABLED; GOOS = $env:GOOS; GOARCH = $env:GOARCH }
Push-Location $moduleDir
try {
    $env:CGO_ENABLED = '0'
    $env:GOOS = $goos
    $env:GOARCH = $goarch
    & go build -trimpath -ldflags "-s -w -X main.version=$version -X main.commit=$commit -X main.date=$date" -o $out ./cmd/jobboard
    if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }
}
finally {
    Pop-Location
    foreach ($name in $saved.Keys) {
        if ($null -eq $saved[$name]) { Remove-Item "env:$name" -ErrorAction SilentlyContinue }
        else { Set-Item "env:$name" $saved[$name] }
    }
}

Write-Output $out
