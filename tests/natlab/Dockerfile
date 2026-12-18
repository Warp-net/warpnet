FROM debian:trixie-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
      iproute2 nftables conntrack procps \
    && rm -rf /var/lib/apt/lists/*

ENTRYPOINT ["/natlab/topology.sh"]
