# RSS-Bridge, upstream sha-8ab9d8b (The Unlicense).
# Keep the verified upstream base; only align the connection timeout with Hypetrain.
FROM rssbridge/rss-bridge:sha-8ab9d8b@sha256:7c100c137370b3f958007a7d5ec0827bfd4fea23260b53efa593ec47763b0a54
COPY set-connect-timeout.sh /tmp/hypetrain-set-connect-timeout.sh
RUN sh /tmp/hypetrain-set-connect-timeout.sh /app/lib/http.php \
    && rm /tmp/hypetrain-set-connect-timeout.sh
