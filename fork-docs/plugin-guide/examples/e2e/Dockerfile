FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2
WORKDIR /cloudreve
RUN apk add --no-cache ca-certificates tzdata
COPY cloudreve ./cloudreve
RUN chmod +x ./cloudreve
EXPOSE 5212
ENTRYPOINT ["./cloudreve"]
