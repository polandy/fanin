#!/bin/sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" img sh -c true
docker run --rm img true
