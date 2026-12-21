# Postgres for Syltech: Alpine's own PostgreSQL 17 package, ~45 MB instead of the official image's ~440 MB.
# What it leaves out is JIT (LLVM, ~200 MB; we run with jit=off) and extras we don't use. Same major version, same
# data folder (/var/lib/postgresql/data) and the same postgres user (uid 70) as postgres:17-alpine, so either image
# opens the other's data. Minor updates (17.x) come with a rebuild; a major one (18) is a dump and restore as always.
FROM alpine:3.22
RUN apk add --no-cache postgresql17 postgresql17-client su-exec tzdata \
 && mkdir -p /var/lib/postgresql/data /run/postgresql \
 && chown -R postgres:postgres /var/lib/postgresql /run/postgresql
ENV PGDATA=/var/lib/postgresql/data LANG=en_US.utf8
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
# Fast shutdown: open sessions are ended and everything written is flushed, so a stop never waits on an idle client.
STOPSIGNAL SIGINT
EXPOSE 5432
CMD ["postgres"]
