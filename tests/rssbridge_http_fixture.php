<?php
// Local-only PHP integration for the built RSS-Bridge image. The peer accepts
// a delayed CONNECT and serves verified TLS; never contacts an upstream.
declare(strict_types=1);

[$self, $mode, $certs] = $argv;
function headersFrom($conn): string
{
    $first = fgets($conn);
    if ($first === false) {
        throw new RuntimeException('Missing request');
    }
    while (($line = fgets($conn)) !== false && trim($line) !== '') {
    }
    return trim($first);
}

if ($mode === 'peer') {
    $opts = stream_context_create(['ssl' => [
        'local_cert' => "$certs/cert.pem", 'local_pk' => "$certs/key.pem",
    ]]);
    $server = stream_socket_server('tcp://127.0.0.1:0', $errno, $errstr, STREAM_SERVER_BIND | STREAM_SERVER_LISTEN, $opts);
    if (!$server) {
        throw new RuntimeException('Cannot create loopback fixture');
    }
    echo stream_socket_get_name($server, false), "\n";
    fflush(STDOUT);
    $conn = stream_socket_accept($server, 8);
    if (!$conn || headersFrom($conn) !== 'CONNECT 127.0.0.1:443 HTTP/1.1') {
        throw new RuntimeException('Expected CONNECT');
    }
    usleep(1_600_000);
    fwrite($conn, "HTTP/1.1 200 Connection established\r\n\r\n");
    if (stream_socket_enable_crypto($conn, true, STREAM_CRYPTO_METHOD_TLS_SERVER) !== true
        || !str_starts_with(headersFrom($conn), 'GET /feed HTTP/')) {
        throw new RuntimeException('Expected a trusted TLS request');
    }
    $body = '<rss><channel><title>Fixture</title></channel></rss>';
    fwrite($conn, "HTTP/1.1 200 OK\r\nContent-Type: application/rss+xml\r\nCache-Control: no-store\r\nConnection: close\r\nContent-Length: " . strlen($body) . "\r\n\r\n" . $body);
    fclose($conn);
    exit(0);
}

$root = getenv('RSSBRIDGE_TEST_SOURCE') ?: '/app';
foreach (['Configuration', 'http', 'url', 'network', 'contents'] as $file) {
    require_once "$root/lib/$file.php";
}
$timeout = getenv('RSSBRIDGE_HTTP_TIMEOUT');
if ($timeout === false) {
    throw new RuntimeException('No Compose HTTP timeout');
}
// Only permit loopback fixtures inside this test process. The container runs
// with --network none; no production file, credential or config is changed.
Configuration::loadConfiguration([
    'http' => ['allow_private_addresses' => true, 'allow_reserved_addresses' => true],
    'proxy' => ['url' => ''],
], ['RSSBRIDGE_HTTP_TIMEOUT' => $timeout]);
$container = ['http_client' => new CurlHttpClient(), 'cache' => new class {
    public function get($key) { return null; }
    public function set($key, $value, $ttl) { }
}];
if ((int) Configuration::getConfig('http', 'timeout') !== 20) {
    throw new RuntimeException('Expected total budget from Compose to equal 20s');
}
$child = proc_open([PHP_BINARY, __FILE__, 'peer', $certs], [1 => ['pipe', 'w'], 2 => STDERR], $pipes);
if (!is_resource($child)) {
    throw new RuntimeException('Cannot start local TLS fixture');
}
try {
    $address = trim((string) fgets($pipes[1]));
    if (!preg_match('/^127\.0\.0\.1:\d+$/D', $address)) {
        throw new RuntimeException('Unexpected fixture address');
    }
    Configuration::setConfig('proxy', 'url', 'http://' . $address);
    $start = hrtime(true);
    $body = getContents('https://127.0.0.1/feed', [], [CURLOPT_CAINFO => "$certs/cert.pem", CURLOPT_NOPROXY => '']);
    if (!str_contains($body, '<title>Fixture</title>')) {
        throw new RuntimeException('Missing local feed');
    }
    printf("Slow TLS CONNECT: feed received in %.2fs\n", (hrtime(true) - $start) / 1e9);
} finally {
    fclose($pipes[1]);
    proc_terminate($child);
    proc_close($child);
}
Configuration::setConfig('proxy', 'url', '');
foreach ([['https', 12], ['http', 20]] as [$scheme, $expected]) {
    // TCP connects to the local listening socket; no TLS handshake or HTTP
    // response follows. Discriminates the connect budget from the total.
    $server = stream_socket_server('tcp://127.0.0.1:0', $errno, $errstr);
    if (!$server) {
        throw new RuntimeException('Cannot create timeout fixture');
    }
    try {
        $url = "$scheme://" . stream_socket_get_name($server, false) . '/stall';
        $start = hrtime(true);
        getContents($url, [], [CURLOPT_NOPROXY => '*']);
        throw new RuntimeException('Expected a real cURL timeout');
    } catch (HttpException $e) {
        $elapsed = (hrtime(true) - $start) / 1e9;
        if (!str_contains($e->getMessage(), ': 28 (') || $elapsed < $expected - 1.2 || $elapsed > $expected + 4) {
            throw new RuntimeException("Unexpected $scheme failure after {$elapsed}s: " . $e->getMessage());
        }
        printf("%s stall: cURL 28 after %.2fs (expected %ds)\n", $scheme, $elapsed, $expected);
    } finally {
        fclose($server);
    }
}
