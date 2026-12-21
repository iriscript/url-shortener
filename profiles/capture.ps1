# Captures a heap profile of the shortener under a reproducible load.
#
# Usage:
#   powershell -ExecutionPolicy Bypass -File profiles\capture.ps1 -Output profiles\base.pprof
#
# The load is driven by cmd/loadgen with a fixed request count and a fixed seed, so two
# captures (before and after an optimization) are directly comparable. Changing any of the
# parameters below invalidates the comparison.

param(
    [string]$Output      = 'profiles\base.pprof',
    [string]$Address     = 'localhost:8080',
    [string]$PprofAddr   = 'localhost:8081',
    [int]   $Requests    = 100000,
    [int]   $Concurrency = 50,
    [int]   $Seed        = 42,
    [int]   $Users       = 8,
    [int]   $SeedURLs    = 5000,
    # One heap sample per 4 KiB instead of the runtime default of 512 KiB. The default is far
    # too coarse to diff two profiles: rows move in 512 KiB steps, so a real difference of a
    # few MB disappears into quantisation noise.
    [int]   $MemProfileRate = 4096
)

$ErrorActionPreference = 'Stop'

New-Item -ItemType Directory -Force profiles, bin | Out-Null

Write-Host '==> building'
go build -o bin\shortener.exe .\cmd\shortener
if ($LASTEXITCODE -ne 0) { throw 'failed to build cmd/shortener' }
go build -o bin\loadgen.exe .\cmd\loadgen
if ($LASTEXITCODE -ne 0) { throw 'failed to build cmd/loadgen' }

# In-memory storage: no -f and no -d, so the run is hermetic and the retained maps of
# MemoryRepository are what shows up in inuse_space.
Write-Host "==> starting the server on $Address (pprof on $PprofAddr)"
$srv = Start-Process -FilePath bin\shortener.exe -PassThru `
    -ArgumentList '-a', $Address, '-b', "http://$Address", '-pprof', $PprofAddr, `
                  '-memprofilerate', $MemProfileRate `
    -RedirectStandardError bin\server.err.log -RedirectStandardOutput bin\server.out.log

try {
    # curl.exe is used throughout instead of Invoke-WebRequest: the latter times out against
    # these local ports in this environment, and curl writes the binary profile verbatim.
    $ready = $false
    foreach ($i in 1..50) {
        $code = (& curl.exe -s -o NUL -w '%{http_code}' --max-time 2 "http://$PprofAddr/debug/pprof/")
        if ($code -eq '200') {
            $ready = $true
            break
        }
        Start-Sleep -Milliseconds 200
    }
    if (-not $ready) { throw 'the server did not become ready' }

    Write-Host '==> generating load'
    & bin\loadgen.exe -addr "http://$Address" -requests $Requests -concurrency $Concurrency `
        -seed $Seed -users $Users -seed-urls $SeedURLs
    if ($LASTEXITCODE -ne 0) { throw 'loadgen reported a failure' }

    # The heap profile is fetched TWICE and only the second one is kept.
    #
    # sync.Pool uses a victim cache: at the start of a GC the victim cache is dropped and the
    # primary cache is moved into it, so a pooled object only becomes unreachable after TWO
    # GC cycles. With a single heap?gc=1 the pooled gzip writers are still reported as live,
    # which would make the inuse_space diff come out positive after pooling is introduced.
    Write-Host '==> collecting the heap profile (first GC cycle, discarded)'
    & curl.exe -s --fail --max-time 60 -o bin\_discard.pprof "http://$PprofAddr/debug/pprof/heap?gc=1"
    if ($LASTEXITCODE -ne 0) { throw 'failed to fetch the warm-up heap profile' }

    Write-Host "==> collecting the heap profile -> $Output"
    & curl.exe -s --fail --max-time 60 -o $Output "http://$PprofAddr/debug/pprof/heap?gc=1"
    if ($LASTEXITCODE -ne 0) { throw 'failed to fetch the heap profile' }
} finally {
    Stop-Process -Id $srv.Id -Force -ErrorAction SilentlyContinue
    Remove-Item bin\_discard.pprof -ErrorAction SilentlyContinue
}

Write-Host "==> wrote $Output"
Get-Item $Output | Select-Object Name, Length, LastWriteTime
