# expect: render.GitService.service_id 'my-service' is not a Render service id
import forge.platforms.render

bad = render.GitService {service_id = "my-service"}
