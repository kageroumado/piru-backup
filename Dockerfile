FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags=-s -o /piru-backup ./cmd/piru-backup
RUN mkdir /data

FROM scratch
COPY --from=build /piru-backup /piru-backup
COPY --from=build --chown=1000:1000 /data /data
USER 1000:1000
ENV PIRU_BACKUP_DATA=/data PIRU_BACKUP_LISTEN=:8788
VOLUME /data
EXPOSE 8788
ENTRYPOINT ["/piru-backup"]
CMD ["serve"]
