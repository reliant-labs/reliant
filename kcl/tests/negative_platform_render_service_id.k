# expect: render.Service.service_id 'https://api.render.com/deploy/srv-abc123?key=k' is not a Render service id
import forge.platforms.render

bad = render.Service {service_id = "https://api.render.com/deploy/srv-abc123?key=k"}
