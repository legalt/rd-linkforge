FROM golang:1.25 AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /linkforged ./cmd/linkforged

FROM alpine:3.23
COPY --from=build /linkforged /linkforged
USER 1000:1000
EXPOSE 6060 7070 8080
ENTRYPOINT ["/linkforged"]
