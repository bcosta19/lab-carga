# syntax=docker/dockerfile:1
# Ambiente Laravel padrão do lab-carga: PHP-FPM de produção (sem dependências de
# dev, com OPcache e caches do Laravel) e nginx com os assets compilados.
#
# Contexto: o código enviado no .zip. Os arquivos deste diretório chegam pelo
# contexto nomeado "lab" (docker build --build-context lab=runtime/laravel).
#
# Alvos: app (php-fpm), web (nginx) e seed (app + dependências de dev, só para o
# db:seed: as factories usam o Faker, que fica em require-dev).

ARG PHP=8.4
# fpm (Debian, glibc) ou fpm-alpine (musl). O glibc costuma ser mais rápido no
# alocador de memória; o Alpine gera imagens menores.
ARG VARIANTE=fpm

FROM php:${PHP}-${VARIANTE} AS base
COPY --from=mlocati/php-extension-installer:2 /usr/bin/install-php-extensions /usr/local/bin/
RUN install-php-extensions pdo_mysql pdo_pgsql intl gd zip bcmath opcache pcntl exif redis
COPY --from=lab php.ini /usr/local/etc/php/conf.d/zz-lab.ini
COPY --from=lab www.conf /usr/local/etc/php-fpm.d/zz-lab.conf
COPY --from=composer:2 /usr/bin/composer /usr/bin/composer
WORKDIR /var/www/html

# Dependências PHP (sem scripts: o package:discover roda no estágio final).
FROM base AS vendor
COPY composer.json composer.lock* ./
RUN composer install --no-dev --no-scripts --no-autoloader --no-interaction --prefer-dist --no-progress

FROM base AS vendor-dev
COPY composer.json composer.lock* ./
RUN composer install --no-scripts --no-autoloader --no-interaction --prefer-dist --no-progress

# Assets do front-end (Vite/Mix), se o projeto tiver script de build.
FROM node:22-bookworm-slim AS assets
WORKDIR /app
COPY . .
COPY --from=vendor /var/www/html/vendor ./vendor
RUN if [ -f package.json ] && grep -q '"build"' package.json; then \
        if [ -f package-lock.json ]; then npm ci --no-audit --no-fund; else npm install --no-audit --no-fund; fi \
        && npm run build; \
    fi \
    && mkdir -p public

FROM base AS app
COPY . .
COPY --from=vendor /var/www/html/vendor ./vendor
COPY --from=assets /app/public ./public
# As pastas antes do dump-autoload: o package:discover dele exige bootstrap/cache, que
# não vem no zip quando está vazia no git (git archive não guarda pastas vazias).
RUN mkdir -p storage/app/private storage/app/public storage/framework/cache/data \
        storage/framework/sessions storage/framework/views storage/logs bootstrap/cache \
    && composer dump-autoload --no-dev --classmap-authoritative --no-interaction \
    && php artisan package:discover --ansi \
    && chown -R www-data:www-data storage bootstrap/cache
COPY --from=lab --chmod=755 entrypoint.sh /usr/local/bin/lab-entrypoint
ENTRYPOINT ["lab-entrypoint"]
CMD ["php-fpm"]

FROM app AS seed
COPY --from=vendor-dev /var/www/html/vendor ./vendor
RUN composer dump-autoload --no-interaction && php artisan package:discover --ansi
ENTRYPOINT ["docker-php-entrypoint"]
CMD ["php", "artisan", "db:seed", "--force"]

FROM nginx:1.29-alpine AS web
RUN apk add --no-cache openssl \
    && openssl req -x509 -nodes -newkey rsa:2048 -days 3650 -subj /CN=web \
        -keyout /etc/nginx/lab.key -out /etc/nginx/lab.crt 2>/dev/null
COPY --from=lab nginx.conf /etc/nginx/nginx.conf
COPY --from=lab default.conf /etc/nginx/conf.d/default.conf
COPY --from=app /var/www/html/public /var/www/html/public
