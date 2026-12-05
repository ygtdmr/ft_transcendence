# The ingress image: the frontend's production build, served by the same unprivileged nginx that
# terminates TLS and routes /api and /ws (deploy/ingress/nginx.conf, mounted read-only by Compose).
#
# Build context: frontend/ (docker-compose.yml), so nothing of the backend, secrets/ or certs/ is
# sent to the builder; Dockerfile.dockerignore next to this file keeps node_modules, dist and any
# local .env out. Vite ignores the VITE_MOCK_* switches in a production build.
FROM node:22.23.5-alpine AS build

WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY . .
RUN npm run build

FROM nginxinc/nginx-unprivileged:1.29-alpine
COPY --from=build /app/dist /usr/share/nginx/html
