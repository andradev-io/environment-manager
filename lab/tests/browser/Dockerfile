# Browser tests of the lab. The image tag and the @playwright/test version must match.
FROM mcr.microsoft.com/playwright:v1.66.0-noble
WORKDIR /e2e
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
ENTRYPOINT ["npx", "playwright", "test"]
