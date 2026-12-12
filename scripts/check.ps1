# Local Go gate, mirroring .github/workflows/go.yml (Windows side).
# Stops at the first failing step; exit code is the verdict.
$ErrorActionPreference = "Continue"

function Fail([string]$Name) {
    Write-Host "FAIL: $Name"
    exit 1
}

foreach ($cmd in "go", "gofmt") {
    if (!(Get-Command $cmd -ErrorAction SilentlyContinue)) { Fail "$cmd on PATH" }
}

function Step([string]$Name, [scriptblock]$Body) {
    Write-Host "==> $Name"
    $global:LASTEXITCODE = 1
    & $Body
    if ($LASTEXITCODE -ne 0) { Fail $Name }
    Write-Host "PASS: $Name"
}

Step "gofmt -l clean" {
    $bad = @(gofmt -l . 2>&1)
    $code = $LASTEXITCODE
    if ($code -ne 0 -or $bad.Count -gt 0) {
        $bad | ForEach-Object { Write-Host "gofmt: $_" }
        $global:LASTEXITCODE = 1
    } else {
        $global:LASTEXITCODE = 0
    }
}

Step "go vet ./..." { go vet ./... }

Step "go test ./... (with coverage)" { go test -cover ./... }

Step "govulncheck ./..." {
    if (Get-Command govulncheck -ErrorAction SilentlyContinue) {
        govulncheck ./...
    } else {
        go run golang.org/x/vuln/cmd/govulncheck@latest ./...
    }
}

$tmp = Join-Path ([IO.Path]::GetTempPath()) ("attendancething-check-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force $tmp | Out-Null
$oldCgo, $oldGoos, $oldGoarch = $env:CGO_ENABLED, $env:GOOS, $env:GOARCH
$env:CGO_ENABLED = "0"; $env:GOARCH = "amd64"
Step "build windows/amd64" {
    $env:GOOS = "windows"
    go build -trimpath -o (Join-Path $tmp "attendancething.exe") .
}
Step "build linux/amd64" {
    $env:GOOS = "linux"
    go build -trimpath -o (Join-Path $tmp "attendancething") .
}
$env:CGO_ENABLED, $env:GOOS, $env:GOARCH = $oldCgo, $oldGoos, $oldGoarch
Get-Item (Join-Path $tmp "attendancething.exe"), (Join-Path $tmp "attendancething") |
    ForEach-Object { Write-Host ("binary-size: {0} {1} bytes" -f $_.Name, $_.Length) }
Remove-Item -Recurse -Force $tmp

Write-Host "ALL PASS"
exit 0
