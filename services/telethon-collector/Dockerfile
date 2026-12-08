FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY collector/ ./collector/
ENV TELETHON_SESSION_PATH=/data/telethon.session
VOLUME /data
CMD ["python", "-m", "collector.main"]
