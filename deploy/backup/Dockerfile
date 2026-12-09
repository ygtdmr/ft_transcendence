# The backup job: the PostgreSQL client tools of the server's own version (pg_dump must not be
# older than the server), and the script. Build context: deploy/backup.
FROM postgres:17.12-alpine

# A fresh named volume mounted at /backups takes this directory's owner, so the job writes there
# without root. 70 is the image's postgres user.
RUN mkdir -p /backups && chown 70:70 /backups && chmod 0755 /backups

COPY --chmod=0555 backup.sh /usr/local/bin/backup.sh

USER 70
ENTRYPOINT ["/usr/local/bin/backup.sh"]
