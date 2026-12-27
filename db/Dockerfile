# PostgreSQL 17 (Alpine, like before) with the pgvector extension for the AI music search.
# Alpine on purpose: an existing data directory keeps its text collation (switching to the
# Debian-based pgvector/pgvector image would silently change the sort order of text indexes).
FROM postgres:17-alpine AS build
ARG PGVECTOR_VERSION=v0.8.0
# OPTFLAGS="": no -march=native, the image runs on any x86-64; with_llvm=no: no JIT bitcode
RUN apk add --no-cache --virtual .build git build-base \
 && git clone --depth 1 --branch "$PGVECTOR_VERSION" https://github.com/pgvector/pgvector.git /tmp/pgvector \
 && cd /tmp/pgvector \
 && make OPTFLAGS="" with_llvm=no \
 && make install DESTDIR=/out with_llvm=no

FROM postgres:17-alpine
COPY --from=build /out/usr/local/lib/postgresql/ /usr/local/lib/postgresql/
COPY --from=build /out/usr/local/share/postgresql/extension/ /usr/local/share/postgresql/extension/
