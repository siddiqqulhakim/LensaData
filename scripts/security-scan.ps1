<#
.SYNOPSIS
    Runs the $0 local Docker security baseline for LensaData (Windows PowerShell 5.1+).
.DESCRIPTION
    Executes static & container security scans using official Docker images:
      - Gitleaks (full git history secret scan)
      - Semgrep OSS (SAST for Go, Python, TypeScript/React, Dockerfile)
      - Trivy (filesystem vulnerabilities, IaC misconfigs, and optional Docker images)
    Optionally runs DAST (-IncludeDast) against a running local LensaData stack:
      - OWASP ZAP OpenAPI scan against api/openapi.yaml
      - Nuclei HTTP/misconfig/header checks against the frontend
.EXAMPLE
    .\scripts\security-scan.ps1
.EXAMPLE
    .\scripts\security-scan.ps1 -IncludeImages -IncludeDast
#>
[CmdletBinding()]
param(
    [switch]$IncludeImages,
    [switch]$IncludeDast,
    [string]$FrontendUrl = "http://host.docker.internal:3000",
    [string]$ApiUrl = "http://host.docker.internal:8080"
)

$ErrorActionPreference = "Continue"
$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$ReportDir = Join-Path $RepoRoot "security-reports"
New-Item -ItemType Directory -Force -Path $ReportDir | Out-Null

if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
    Write-Error "Docker is required to run this script."
    exit 1
}

function Invoke-Step {
    param([string]$Title, [scriptblock]$Action)
    Write-Host "`n============================================================" -ForegroundColor Cyan
    Write-Host "  $Title" -ForegroundColor Cyan
    Write-Host "============================================================" -ForegroundColor Cyan
    & $Action
    if ($LASTEXITCODE -ne 0) {
        Write-Host "[!] $Title reported findings or non-zero exit code ($LASTEXITCODE). Check security-reports/." -ForegroundColor Yellow
    } else {
        Write-Host "[OK] $Title passed with no blocking findings." -ForegroundColor Green
    }
}

# 1. Gitleaks: full git history secret scan
Invoke-Step "1/3 Gitleaks (Git History Secret Scan)" {
    docker run --rm `
        -v "${RepoRoot}:/repo:ro" `
        -v "${ReportDir}:/reports" `
        zricethezav/gitleaks:latest `
        detect --source=/repo --gitleaks-ignore-path=/repo/.gitleaksignore --report-format=json --report-path=/reports/gitleaks.json --verbose
}

# 2. Semgrep OSS: SAST across Go, Python, TS/React, Dockerfile, Secrets
Invoke-Step "2/3 Semgrep OSS (Multi-Language SAST)" {
    docker run --rm `
        -v "${RepoRoot}:/src:ro" `
        -v "${ReportDir}:/reports" `
        semgrep/semgrep:latest `
        semgrep scan /src `
        --config p/default `
        --config p/golang `
        --config p/python `
        --config p/typescript `
        --config p/react `
        --config p/dockerfile `
        --config p/secrets `
        --metrics=off `
        --json-output=/reports/semgrep.json
}

# 3. Trivy: Repo filesystem + IaC misconfiguration scan (skip untracked local .env & build caches)
Invoke-Step "3/3 Trivy (Filesystem, Dependencies & IaC Misconfig)" {
    docker run --rm `
        -v "${RepoRoot}:/repo:ro" `
        -v "${ReportDir}:/reports" `
        -v "lensadata_trivy_cache:/root/.cache/trivy" `
        aquasec/trivy:latest `
        fs /repo `
        --skip-files /repo/.env `
        --skip-dirs /repo/frontend/node_modules `
        --skip-dirs /repo/security-reports `
        --scanners vuln,misconfig,secret `
        --severity MEDIUM,HIGH,CRITICAL `
        --ignore-unfixed `
        --format json `
        --output /reports/trivy-fs.json
}

# Optional: Scan built local Docker images (requires `docker compose ... build` first)
if ($IncludeImages) {
    foreach ($img in @("lensadata-api:local", "lensadata-ingestion-worker:local", "lensadata-frontend:local")) {
        $safeName = $img -replace "[:/]", "-"
        Invoke-Step "Trivy Image Scan ($img)" {
            docker run --rm `
                -v "//var/run/docker.sock:/var/run/docker.sock" `
                -v "${ReportDir}:/reports" `
                -v "lensadata_trivy_cache:/root/.cache/trivy" `
                aquasec/trivy:latest `
                image $img `
                --severity HIGH,CRITICAL `
                --ignore-unfixed `
                --format json `
                --output "/reports/trivy-$safeName.json"
        }
    }
}

# Optional: DAST against running local LensaData stack (`make up` / docker compose up)
if ($IncludeDast) {
    Invoke-Step "DAST 1/2 OWASP ZAP OpenAPI Scan ($ApiUrl)" {
        docker run --rm `
            --add-host=host.docker.internal:host-gateway `
            -v "${RepoRoot}/api:/zap/wrk/api:ro" `
            -v "${ReportDir}:/zap/wrk/reports" `
            ghcr.io/zaproxy/zaproxy:stable `
            zap-api-scan.py `
            -t /zap/wrk/api/openapi.yaml `
            -f openapi `
            -O $ApiUrl `
            -r /zap/wrk/reports/zap-api-report.html `
            -J /zap/wrk/reports/zap-api-report.json
    }

    Invoke-Step "DAST 2/2 Nuclei Quick Web & Header Scan ($FrontendUrl)" {
        docker run --rm `
            --add-host=host.docker.internal:host-gateway `
            -v "${ReportDir}:/reports" `
            projectdiscovery/nuclei:latest `
            -u $FrontendUrl `
            -tags misconfig,exposure,headers,cve `
            -severity low,medium,high,critical `
            -jsonl -o /reports/nuclei.jsonl
    }
}

Write-Host "`nAll reports saved under: $ReportDir" -ForegroundColor Cyan
