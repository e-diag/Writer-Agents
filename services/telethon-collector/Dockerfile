FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY collector/ ./collector/
RUN useradd --uid 10001 --create-home collector && mkdir -p /data && chown collector /data
USER collector
ENV TELETHON_SESSION_PATH=/data/session/collector MEDIA_DIR=/data/media
ENTRYPOINT ["python", "-m", "collector.main"]
CMD ["run"]
