#Requires -Version 7
param(
    [Parameter(Mandatory)]
    [ValidateSet('Initial', 'Outage', 'Recovery', 'Persistence')]
    [string]$Phase,
    [uri]$Api = 'http://127.0.0.1:8080'
)

$ErrorActionPreference = 'Stop'
if (-not $Api.IsLoopback -or $Api.Scheme -ne 'http') {
    throw 'Use a local test API with temporary databases.'
}

function Invoke-LibraryCheck {
    param(
        [string]$Method,
        [string]$Path,
        [int]$ExpectedStatus,
        [string]$Token,
        [hashtable]$Body,
        [string]$ExpectedCode
    )
    $request = @{
        Uri = $Api.AbsoluteUri.TrimEnd('/') + $Path
        Method = $Method
        TimeoutSec = 5
        SkipHttpErrorCheck = $true
        NoProxy = $true
    }
    if ($Token) { $request.Headers = @{ Authorization = "Bearer $Token" } }
    if ($Body) {
        $request.ContentType = 'application/json'
        $request.Body = $Body | ConvertTo-Json -Compress
    }
    $elapsed = [Diagnostics.Stopwatch]::StartNew()
    $response = Invoke-WebRequest @request
    $elapsed.Stop()
    if ($response.StatusCode -ne $ExpectedStatus) {
        throw "$Method $Path returned $($response.StatusCode), expected $ExpectedStatus"
    }
    $data = if ($response.Content.Length) { $response.Content | ConvertFrom-Json }
    if ($ExpectedCode -and $data.error.code -ne $ExpectedCode) {
        throw "$Method $Path returned an unexpected error code"
    }
    if ($ExpectedStatus -eq 503 -and $elapsed.ElapsedMilliseconds -gt 4000) {
        throw "$Method $Path exceeded the Catalog timeout plus HTTP overhead"
    }
    Write-Host "$Method $Path -> $ExpectedStatus ($($elapsed.ElapsedMilliseconds) ms)"
    return $data
}

$accounts = @{}
foreach ($name in 'alice', 'bob') {
    $login = @{ username = $name; password = 'disposable-mh004a-smoke-password' }
    if ($Phase -eq 'Initial') {
        $null = Invoke-LibraryCheck POST '/api/auth/register' 201 -Body $login
    }
    $session = Invoke-LibraryCheck POST '/api/auth/login' 200 -Body $login
    if (-not $session.token -or $session.user.username -ne $name) { throw "Unexpected login for $name" }
    $accounts[$name] = $session
}

$alice = $accounts.alice.token
$bob = $accounts.bob.token
$library = '/api/library'
$entry = "$library/manga-001"
$progress = "$entry/progress"
$add = @{ manga_id = 'manga-001'; status = 'reading' }

switch ($Phase) {
    'Initial' {
        $add.user_id = $accounts.bob.user.id
        $created = Invoke-LibraryCheck POST $library 201 -Token $alice -Body $add
        if ($created.manga_id -ne 'manga-001' -or $created.chapter -ne 0 -or $created.version -ne 1 -or
            $created.title -ne 'Lanterns Beyond the Vale' -or $created.total_chapters -ne 42) {
            throw 'Unexpected initial entry'
        }
        $bobLibrary = Invoke-LibraryCheck GET $library 200 -Token $bob
        if ($bobLibrary.items.Count -ne 0) { throw "Bob can see Alice's library entry" }
        $null = Invoke-LibraryCheck PATCH $entry 404 -Token $bob -Body @{ status = 'completed' } -ExpectedCode not_found
        $null = Invoke-LibraryCheck PUT $progress 404 -Token $bob -Body @{ chapter = 12 } -ExpectedCode not_found
        $null = Invoke-LibraryCheck DELETE $entry 404 -Token $bob -ExpectedCode not_found
        $add.Remove('user_id')
        $null = Invoke-LibraryCheck POST $library 201 -Token $bob -Body $add
        $saved = Invoke-LibraryCheck PUT $progress 200 -Token $alice -Body @{ chapter = 12; expected_version = 1 }
        if ($saved.chapter -ne 12 -or $saved.version -ne 2) { throw 'Expected chapter 12, version 2' }
        $stale = Invoke-LibraryCheck PUT $progress 409 -Token $alice -Body @{ chapter = 1; expected_version = 1 } -ExpectedCode conflict
        if ($stale.current.chapter -ne 12 -or $stale.current.version -ne 2) { throw 'Unexpected conflict snapshot' }
        $null = Invoke-LibraryCheck PUT $progress 400 -Token $alice -Body @{ chapter = 43 } -ExpectedCode invalid_request
        $null = Invoke-LibraryCheck POST $library 409 -Token $alice -Body $add -ExpectedCode conflict
    }
    'Outage' {
        $null = Invoke-LibraryCheck GET $library 503 -Token $alice -ExpectedCode service_unavailable
        $null = Invoke-LibraryCheck POST $library 503 -Token $alice -Body @{ manga_id = 'manga-002'; status = 'reading' } -ExpectedCode service_unavailable
        $null = Invoke-LibraryCheck PUT $progress 503 -Token $alice -Body @{ chapter = 13; expected_version = 2 } -ExpectedCode service_unavailable
        $null = Invoke-LibraryCheck GET '/api/health' 200
        $changed = Invoke-LibraryCheck PATCH $entry 200 -Token $alice -Body @{ status = 'completed' }
        if ($changed.status -ne 'completed' -or $changed.chapter -ne 12 -or $changed.version -ne 2) {
            throw 'Status update changed progress during the outage'
        }
        $null = Invoke-LibraryCheck DELETE $entry 204 -Token $bob
    }
    'Recovery' {
        $list = Invoke-LibraryCheck GET $library 200 -Token $alice
        if ($list.items.Count -ne 1 -or $list.items[0].chapter -ne 12 -or $list.items[0].version -ne 2) {
            throw 'Rejected writes changed stored progress'
        }
        $null = Invoke-LibraryCheck POST $library 201 -Token $alice -Body @{ manga_id = 'manga-002'; status = 'plan_to_read' }
        $saved = Invoke-LibraryCheck PUT $progress 200 -Token $alice -Body @{ chapter = 13; expected_version = 2 }
        if ($saved.chapter -ne 13 -or $saved.version -ne 3) { throw 'Expected chapter 13, version 3 after recovery' }
    }
    'Persistence' {
        $list = Invoke-LibraryCheck GET $library 200 -Token $alice
        $saved = @($list.items | Where-Object manga_id -eq 'manga-001')
        if ($saved.Count -ne 1 -or $saved[0].status -ne 'completed' -or $saved[0].chapter -ne 13 -or $saved[0].version -ne 3) {
            throw 'Library status or progress did not survive API restart'
        }
        $null = Invoke-LibraryCheck DELETE $entry 204 -Token $alice
        $null = Invoke-LibraryCheck PUT $progress 404 -Token $alice -Body @{ chapter = 1 } -ExpectedCode not_found
        $reset = Invoke-LibraryCheck POST $library 201 -Token $alice -Body $add
        if ($reset.chapter -ne 0 -or $reset.version -ne 1) { throw 'Delete and re-add retained previous progress' }
        $bobList = Invoke-LibraryCheck GET $library 200 -Token $bob
        if ($bobList.items.Count -ne 0) { throw "Alice's changes affected Bob's library" }
    }
}
Write-Host "$Phase passed."
