"""
Negative test — an "aggregate" env keeps at most 200 distinct product
properties (its properties, every count's group_by and every funnel step's
where key): the control plane refuses a larger ceiling and holds the env to
off, so a larger union is refused where it is declared rather than as an
invalid shape at deploy.
"""

# expect: keeps 208 distinct product properties

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        analytics = forge.ProjectAnalytics {
            mode = "aggregate"
            funnels = [forge.Funnel {
                id = "f${i}", by = "person", window = "7d"
                steps = [forge.Step {event = "e${j}", where = {"k${i}_${j}_${n}": "v" for n in range(8)}} for j in range(2)]
            } for i in range(13)]
        }
    }
})
