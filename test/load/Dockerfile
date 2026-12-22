FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends git openssh-client ca-certificates && rm -rf /var/lib/apt/lists/*
COPY outcast e2e.test /usr/local/bin/
