# TransitLog web image: the built React app served by Caddy, which also
# reverse-proxies /api to the API container, so the browser sees one origin
# (no CORS) locally and on AWS. Caddy terminates TLS: a local certificate
# for SITE_ADDRESS=localhost, Let's Encrypt for a real domain.

FROM node:22.12.0-alpine AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
RUN npm run build

FROM caddy:2.8.4-alpine
COPY Caddyfile /etc/caddy/Caddyfile
COPY --from=build /app/dist /srv
