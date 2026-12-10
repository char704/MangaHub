#Requires -Version 7
param(
    [Parameter(Mandatory)]
    [ValidateSet('Setup', 'Release', 'Check', 'Progress')]
    [string]$Phase,
    [uri]$Api = 'http://127.0.0.1:8080',
    [string]$Reader = 'demo',
    [string]$Guest = 'guest',
    [ValidateRange(1, 2147483647)]
    [int]$Chapter = 43
)

$ErrorActionPreference = 'Stop'
if (-not $Api.IsLoopback -or $Api.Scheme -ne 'http') {
    throw 'Use a loopback API with disposable databases.'
}
if (-not $env:MH005_DEMO_PASSWORD) { throw 'Set MH005_DEMO_PASSWORD in this shell.' }
if ($Phase -eq 'Release' -and -not $env:ADMIN_RELEASE_KEY) { throw 'Set ADMIN_RELEASE_KEY in this shell.' }

function Invoke-DemoRequest {
    param(
        [string]$Method, [string]$Path, [int]$Status,
        [hashtable]$Body, [hashtable]$Headers
    )
    $request = @{
        Uri = $Api.AbsoluteUri.TrimEnd('/') + $Path
        Method = $Method
        TimeoutSec = 5
        SkipHttpErrorCheck = $true
        NoProxy = $true
    }
    if ($Body) {
        $request.ContentType = 'application/json'
        $request.Body = $Body | ConvertTo-Json -Compress
    }
    if ($Headers) { $request.Headers = $Headers }
    $result = Invoke-WebRequest @request
    Write-Host "$Method $Path -> $($result.StatusCode)"
    if ($result.StatusCode -ne $Status) { throw "Expected HTTP $Status." }
    if ($result.Content) { return $result.Content | ConvertFrom-Json }
}

$accounts = @{}
foreach ($username in $Reader, $Guest) {
    $credentials = @{ username = $username; password = $env:MH005_DEMO_PASSWORD }
    if ($Phase -eq 'Setup') {
        $null = Invoke-DemoRequest POST '/api/auth/register' 201 -Body $credentials
    }
    $session = Invoke-DemoRequest POST '/api/auth/login' 200 -Body $credentials
    $accounts[$username] = @{ Authorization = "Bearer $($session.token)" }
}

$entry = '/api/library/manga-001'
switch ($Phase) {
    'Setup' {
        foreach ($header in $accounts.Values) {
            $null = Invoke-DemoRequest POST '/api/library' 201 -Headers $header -Body @{
                manga_id = 'manga-001'
                status = 'reading'
            }
        }
    }
    'Release' {
        $path = '/api/admin/manga/manga-001/release'
        $body = @{ total_chapters = $Chapter }
        $null = Invoke-DemoRequest POST $path 401 -Body $body
        $null = Invoke-DemoRequest POST $path 403 -Body $body -Headers $accounts[$Reader]
        $authorized = $accounts[$Reader].Clone()
        $authorized['X-Admin-Release-Key'] = $env:ADMIN_RELEASE_KEY
        $updated = Invoke-DemoRequest POST $path 200 -Body $body -Headers $authorized
        if ($updated.manga_id -ne 'manga-001' -or $updated.total_chapters -ne $Chapter) {
            throw 'Unexpected release response.'
        }
        $null = Invoke-DemoRequest POST $path 400 -Body $body -Headers $authorized
    }
    'Progress' {
        $progress = Invoke-DemoRequest PUT "$entry/progress" 200 -Headers $accounts[$Reader] -Body @{ chapter = $Chapter }
        $other = Invoke-DemoRequest GET '/api/library' 200 -Headers $accounts[$Guest]
        if ($progress.chapter -ne $Chapter -or $other.items.Count -ne 1 -or $other.items[0].chapter -ne 0) {
            throw 'Progress was not saved or another account was affected.'
        }
        Write-Host "$Reader progress $Chapter, $Guest progress 0"
    }
}
if ($Phase -in 'Release', 'Check') {
    $catalog = Invoke-DemoRequest GET '/api/manga/manga-001' 200 -Headers $accounts[$Reader]
    if ($catalog.total_chapters -ne $Chapter) { throw 'Unexpected Catalog chapter total.' }
    Write-Host "Catalog total $($catalog.total_chapters)"
}
