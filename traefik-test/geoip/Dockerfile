FROM golang:1.27-alpine AS build
WORKDIR /src
COPY main.go .
RUN CGO_ENABLED=0 go build -trimpath -o /geoip main.go

FROM scratch
COPY --from=build /geoip /geoip
ENTRYPOINT ["/geoip"]
