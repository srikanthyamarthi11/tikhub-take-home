# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -o /out/api ./cmd/api \
 && go build -o /out/migrate ./cmd/migrate \
 && go build -o /out/mockpay ./cmd/mockpay \
 && go build -o /out/seed ./cmd/seed \
 && go build -o /out/verify ./cmd/verify

FROM alpine:3.20 AS api
RUN adduser -D -u 10001 app
COPY --from=build /out/api /usr/local/bin/api
COPY --from=build /out/migrate /usr/local/bin/migrate
COPY --from=build /out/seed /usr/local/bin/seed
COPY --from=build /out/verify /usr/local/bin/verify
COPY db/migrations /db/migrations
USER app
# Migrate, then seed demo data, then serve -- so `docker compose up` really is
# the only command needed to get a working system with data in it.
CMD ["/bin/sh", "-c", "migrate -dir /db/migrations && seed && api"]

FROM alpine:3.20 AS mockpay
RUN adduser -D -u 10001 app
COPY --from=build /out/mockpay /usr/local/bin/mockpay
USER app
CMD ["mockpay"]
