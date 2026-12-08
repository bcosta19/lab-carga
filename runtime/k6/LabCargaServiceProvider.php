<?php

namespace App\Providers;

use Illuminate\Database\Events\QueryExecuted;
use Illuminate\Foundation\Http\Events\RequestHandled;
use Illuminate\Support\Facades\Event;
use Illuminate\Support\ServiceProvider;

// Métricas por rota para o Lab de carga: consultas ao banco, memória, tempo de CPU e tempo
// total dentro do PHP de cada requisição; e a pilha de chamadas de cada requisição que passa
// de LAB_CARGA_VIGIA segundos, para o relatório mostrar onde ela ficou parada.
// Só age com LAB_CARGA=sim (variável que o laboratório define); as métricas por rota, só
// enquanto o laboratório mantém o arquivo abaixo, ou seja, durante a medição. Em produção
// não faz nada.
class LabCargaServiceProvider extends ServiceProvider
{
    private const FILE = '/tmp/lab-carga-rotas.jsonl';

    private int $queries = 0;

    private float $queryMs = 0;

    // Início da requisição (segundos) e CPU do processo (ms) nesse momento.
    private float $startedAt = 0;

    private float $cpuStartMs = 0;

    public function boot(): void
    {
        if (getenv('LAB_CARGA') !== 'sim' && ($_SERVER['LAB_CARGA'] ?? null) !== 'sim') {
            return;
        }

        // No PHP-FPM o processo atende várias requisições e o getrusage() acumula desde que ele
        // nasceu: a CPU da requisição é a diferença entre agora e este instante, em que o provider sobe.
        $this->startedAt = (float) ($_SERVER['REQUEST_TIME_FLOAT'] ?? (defined('LARAVEL_START') ? LARAVEL_START : microtime(true)));
        $this->cpuStartMs = $this->cpuMs() ?? 0.0;

        $this->watchSlowRequest();

        Event::listen(QueryExecuted::class, function (QueryExecuted $query) {
            $this->queries++;
            $this->queryMs += $query->time;
        });

        // Octane e FrankenPHP reaproveitam o processo: cada requisição começa do zero,
        // inclusive sem o que rodou depois da resposta anterior (terminate).
        Event::listen('Laravel\Octane\Events\RequestReceived', function () {
            $this->queries = 0;
            $this->queryMs = 0;
            // REQUEST_TIME_FLOAT é de quando o worker subiu, não desta requisição.
            $this->startedAt = microtime(true);
            $this->cpuStartMs = $this->cpuMs() ?? 0.0;
            if (function_exists('memory_reset_peak_usage')) {
                memory_reset_peak_usage();
            }
        });

        Event::listen(RequestHandled::class, function (RequestHandled $event) {
            clearstatcache(true, self::FILE);
            if (! is_file(self::FILE)) {
                return;
            }
            $route = $event->request->route();
            $line = [
                'rota' => $event->request->method().' '.($route ? '/'.ltrim($route->uri(), '/') : '(sem rota)'),
                'status' => $event->response->getStatusCode(),
                'consultas' => $this->queries,
                'consultas_ms' => round($this->queryMs, 2),
                'memoria' => memory_get_peak_usage(true),
            ];
            // CPU (usuário + sistema) que o processo gastou na requisição e tempo total dentro
            // do PHP. Tempo alto com CPU baixa é espera (banco, trava, E/S, limite de CPU do container).
            $cpu = $this->cpuMs();
            if ($cpu !== null) {
                $line['cpu_ms'] = round(max(0.0, $cpu - $this->cpuStartMs), 2);
            }
            $line['duracao_ms'] = round(max(0.0, microtime(true) - $this->startedAt) * 1000, 2);
            file_put_contents(self::FILE, json_encode($line)."\n", FILE_APPEND);
        });
    }

    // Vigia de requisição lenta: com o alarme do processo, grava no stderr (o log do
    // container) a pilha de chamadas da requisição que passa do limite, e de novo a cada
    // intervalo. O alarme é do processo: cada requisição o arma ao subir e o cancela ao
    // terminar. Só no PHP-FPM, Apache e CGI, que atendem uma requisição por vez.
    private function watchSlowRequest(): void
    {
        $seconds = (int) (getenv('LAB_CARGA_VIGIA') ?: 0);
        if ($seconds < 1 || ! in_array(PHP_SAPI, ['fpm-fcgi', 'apache2handler', 'cgi-fcgi'], true)
            || ! function_exists('pcntl_alarm') || ! function_exists('pcntl_signal') || ! function_exists('pcntl_async_signals')) {
            return;
        }

        pcntl_async_signals(true);
        pcntl_signal(SIGALRM, function () use ($seconds) {
            $stack = [];
            foreach (debug_backtrace(DEBUG_BACKTRACE_IGNORE_ARGS, 60) as $frame) {
                $stack[] = ($frame['class'] ?? '').($frame['type'] ?? '').$frame['function']
                    .' @ '.str_replace(base_path().'/', '', (string) ($frame['file'] ?? '?')).':'.($frame['line'] ?? 0);
            }
            $record = [
                'pid' => getmypid(),
                'segundos' => round(microtime(true) - $this->startedAt, 1),
                'metodo' => $_SERVER['REQUEST_METHOD'] ?? '-',
                'caminho' => strtok((string) ($_SERVER['REQUEST_URI'] ?? '-'), '?'),
                'pilha' => $stack,
            ];
            $cpu = $this->cpuMs();
            if ($cpu !== null) {
                $record['cpu_ms'] = round(max(0.0, $cpu - $this->cpuStartMs), 1);
            }
            file_put_contents('php://stderr', 'lab-carga.requisicao-lenta '.json_encode($record)."\n");
            pcntl_alarm($seconds);
        });
        pcntl_alarm($seconds);
        register_shutdown_function(static fn () => pcntl_alarm(0));
    }

    // CPU do processo (usuário + sistema) em ms desde que ele começou, ou null sem getrusage().
    // Em Octane com várias requisições ao mesmo tempo no processo (Swoole, FrankenPHP) o valor
    // é do processo inteiro e superestima cada requisição.
    private function cpuMs(): ?float
    {
        $usage = function_exists('getrusage') ? getrusage() : false;
        if ($usage === false) {
            return null;
        }

        return ($usage['ru_utime.tv_sec'] + $usage['ru_stime.tv_sec']) * 1000
            + ($usage['ru_utime.tv_usec'] + $usage['ru_stime.tv_usec']) / 1000;
    }
}
