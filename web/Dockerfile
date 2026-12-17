FROM nginx:1.28-alpine
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY index.html swagger.html /usr/share/nginx/html/
COPY app.js styles.css /usr/share/nginx/html/assets/
