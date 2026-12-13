#!/bin/sh
docker run --rm -v "$PWD:/work" img \
  sh -c true
