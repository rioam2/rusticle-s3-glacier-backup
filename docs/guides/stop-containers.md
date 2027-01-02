# Stop containers during a backup

A database that writes while it is copied can give you a copy that doesn't open. Rusticle can stop containers before it copies a plan's folders and start them again afterwards. This is off until you supply a Docker endpoint, and until then Rusticle has no control over your NAS.

## Set up a socket proxy

Whoever can use the raw Docker socket controls the whole NAS. So don't mount it into Rusticle. Put a socket proxy in between that allows only three things: listing containers, starting one and stopping one.

This uses [wollomatic/socket-proxy](https://github.com/wollomatic/socket-proxy). Save it as `compose.override.yaml` beside your `compose.yaml`, which Compose then reads too:

```yaml
services:
  rusticle:
    networks: [default, docker]
    depends_on: [socket-proxy] # so that Compose stops the proxy last
    stop_grace_period: 2m # to start containers again when Rusticle is stopped
  socket-proxy:
    image: wollomatic/socket-proxy:1
    command:
      - -listenip=0.0.0.0
      - -allowfrom=rusticle
      - -allowGET=/containers/json
      - -allowPOST=/containers/[a-f0-9]+/(start|stop)
    user: "0:0" # root owns the socket
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    read_only: true
    restart: unless-stopped
    volumes: ["/var/run/docker.sock:/var/run/docker.sock:ro"]
    networks: [docker]

networks:
  docker:
    internal: true # only Rusticle and the proxy are in it
```

Start it with `docker compose up -d`. In Rusticle, open Settings, Backups, turn on **Allow stopping containers**, enter `tcp://socket-proxy:2375`, choose **Test**, then save.

The test stops and starts nothing. It warns if the endpoint would also let Rusticle create containers, because that amounts to full control. Some proxies can't allow starting and stopping without that: `tecnativa/docker-socket-proxy` needs `POST=1` for it, which together with `CONTAINERS=1` also allows creating containers.

The proxy limits what someone who gets into Rusticle can do. They could still stop and start every container.

## Choose the containers

Edit a plan, turn on **Stop containers during the backup** and choose them.

- **Only containers that run are stopped.** Rusticle leaves the others alone, and skips one that no longer exists. It knows containers by name, so choose one again after you rename it.
- **Dependents stop first and start last.** A dependent is a container that shares the network of another (`network_mode: "service:vpn"`), or that names it in `depends_on` in the same Compose project.
- **A container that shares the network of a chosen one stops too**, also if you didn't choose it. Otherwise it would run on without a network.
- **Docker gives each container its own time to stop**, 10 seconds unless you set `stop_grace_period`. Give a database enough.
- Rusticle doesn't list itself or containers that share its network, and doesn't stop its socket proxy, because then nothing could start again. It can't recognize a proxy that uses the host's network or that it reaches through a socket, so don't choose that one.
- Don't choose a container that was made with `--rm`. Docker deletes it when it stops.

## What to expect

- **Containers stay stopped for 2 hours at most.** Each plan can set its own limit, from 1 to 168 hours. When it is reached, they start again and the backup goes on. It then ends with warnings and you get an alert, because files that changed meanwhile may not fit together in its snapshot.
- **A first upload can take days.** Make the first backup without stopping containers, then turn this on.
- **They start as soon as the backup ends**, before any other backup, also if it failed, was cancelled or Rusticle is being stopped. Stopping Rusticle can take longer because of that, which is why `stop_grace_period` is set above.
- **If a container can't be stopped, nothing is backed up** and those that were stopped start again. The same goes if Rusticle can't reach Docker. A backup that only seems consistent would be worse.
- **If a container doesn't start again**, you get an alert that names it and says why, and so does the page of the run. The backup keeps its own result. Correct the cause, then start the container yourself. The bell shows it until the plan's next backup that stops containers, because Rusticle doesn't watch them in between.
- **If Rusticle is killed during the backup**, for example by a power cut, it starts the containers when it starts again, before any backup. Use a `restart` policy for Rusticle, or nothing starts it after a crash. One that you started meanwhile keeps running.
- **If Docker doesn't answer when containers have to start**, Rusticle keeps trying, also after a restart, and sends an alert after 5 minutes. Until they are started, no plan stops containers, and after a restart no other backup starts in those 5 minutes either.
- **If Rusticle can't write to its database during the backup**, the containers start at once, and the backup goes on as it does when the time limit is reached.
- **These plans run only on schedule**, or when you run them. A failed backup isn't retried, and one that was missed, cut off or waiting when Rusticle stopped isn't made up for, so that nothing goes down in the daytime.
- **If another backup is running when it is time**, the plan waits for up to 5 minutes and then skips to its next time. The skipped backup is listed in Runs with the reason. Choose a time when no other backup runs, or the plan may be skipped every night. You then get an alert that it is late. Plans that are due at the same time are no problem for one that stops containers, because it goes first, but two such plans need different times.
- **To run late instead**, edit the plan and choose **Wait and run late**. Its containers then stop whenever the other backup ends, which may be in the daytime.
- **A backup that you start yourself always waits** for its turn, also after a restart of Rusticle.
