#!/bin/sh
# Os caches do Laravel dependem das variáveis do container: gerados na subida,
# como num deploy. Só no processo principal (php-fpm), não no worker da fila.
set -e

if [ "$1" = "php-fpm" ]; then
    php artisan optimize --ansi >/dev/null || echo "lab: 'php artisan optimize' falhou; seguindo sem cache" >&2
    php artisan storage:link >/dev/null 2>&1 || true
    chown -R www-data:www-data storage bootstrap/cache
fi

exec docker-php-entrypoint "$@"
