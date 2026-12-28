# Setup helpers for running your own Rei Nation host (docs/deployment.md).
# Targets never overwrite a file that exists: delete it to make a new one.

# openssl runs in the pinned golang image (OpenSSL 3, SHA-1 signing allowed),
# so hosts that refuse SHA-1 (Fedora, RHEL) or lack openssl work the same.
OPENSSL_IMAGE ?= golang:1.27.4
OPENSSL ?= docker run --rm -i --security-opt label=disable -u "$$(id -u):$$(id -g)" \
	-v "$$PWD":/w -w /w $(OPENSSL_IMAGE) sh -c 'umask 077; exec openssl "$$@"' openssl
# The server container's user (Dockerfile); generated files are handed to it.
CONTAINER_UID ?= 65534

BF2142_DIR ?= bf2142-certs
# OpenSpy's sample certificate named only the country (docs/games/bf2142/fesl.md).
BF2142_CERT_SUBJ ?= /C=US
# Path to renwspy's ea_link_token to copy, instead of making a new token.
LINK_TOKEN ?=

# The directory shares bf2142-certs' name, so recipes make it rather than a rule;
# an existing directory keeps its mode.
mkdir = { [ -d $(BF2142_DIR) ] || { mkdir -p $(BF2142_DIR) && chmod 0711 $(BF2142_DIR); }; }
# The container user must be able to enter the directory: others' x bit, or ownership.
access = [ -n "$$(find $(1) -maxdepth 0 \( -perm -0001 -o -user $(CONTAINER_UID) \))" ] || \
	echo 'The container user (UID $(CONTAINER_UID)) cannot enter $(1): chmod 0711 $(1)'

.PHONY: help bf2142-certs

help:
	@echo 'make bf2142-certs   Battlefield 2142 FESL certificate and key, saved-login key and'
	@echo '                    renwspy link token in $(BF2142_DIR)/ (docs/games/bf2142/fesl.md#startup)'
	@echo '  LINK_TOKEN=path   copy renwspy'"'"'s ea_link_token instead of making a new token'

bf2142-certs: $(BF2142_DIR)/fesl-cert.pem $(BF2142_DIR)/strcrypt-key.pem $(BF2142_DIR)/link-token
	@$(call access,$(BF2142_DIR))
	@if [ "$$(id -u)" = 0 ]; then \
		chown $(CONTAINER_UID):$(CONTAINER_UID) $(BF2142_DIR)/*; \
	else \
		echo 'Give the files to the container user (UID $(CONTAINER_UID)):'; \
		echo '  sudo chown $(CONTAINER_UID):$(CONTAINER_UID) $(BF2142_DIR)/*'; \
	fi
	@echo 'Then add bf2142 to REI_NATION_GAMES and set in .env (the key accepts saved logins):'
	@echo '  REI_NATION_BF2142_CERT_DIR=$(abspath $(BF2142_DIR))'
	@echo '  REI_NATION_BF2142_STRCRYPT_KEY=/bf2142-certs/strcrypt-key.pem'
	@echo 'renwspy needs the same link token in RENWSPY_EA_LINK_TOKEN_FILE.'

# A new key beside an existing certificate would not match it.
$(BF2142_DIR)/fesl-key.pem:
	@[ ! -e $(BF2142_DIR)/fesl-cert.pem ] || { echo '$@ is missing but fesl-cert.pem exists: restore the key or delete both'; exit 1; }
	@$(mkdir) && cd $(BF2142_DIR) && $(OPENSSL) genrsa -traditional -out fesl-key.pem.tmp 1024 2>/dev/null \
		&& chmod 0400 fesl-key.pem.tmp && mv fesl-key.pem.tmp fesl-key.pem
	@echo 'made $@'

# Self-signed, 1024-bit RSA, SHA-1 and the CA flag, as OpenSpy's sample.
$(BF2142_DIR)/fesl-cert.pem: | $(BF2142_DIR)/fesl-key.pem
	@cd $(BF2142_DIR) && $(OPENSSL) req -x509 -key fesl-key.pem -sha1 -days 7300 \
		-subj '$(BF2142_CERT_SUBJ)' -addext basicConstraints=critical,CA:TRUE \
		-out fesl-cert.pem.tmp && chmod 0444 fesl-cert.pem.tmp && mv fesl-cert.pem.tmp fesl-cert.pem
	@echo 'made $@'

$(BF2142_DIR)/strcrypt-key.pem:
	@$(mkdir) && cd $(BF2142_DIR) && $(OPENSSL) genrsa -traditional -out strcrypt-key.pem.tmp 1024 2>/dev/null \
		&& chmod 0400 strcrypt-key.pem.tmp && mv strcrypt-key.pem.tmp strcrypt-key.pem
	@echo 'made $@'

$(BF2142_DIR)/link-token:
	@$(mkdir); if [ -n '$(LINK_TOKEN)' ]; then \
		(umask 077; cp '$(LINK_TOKEN)' $@.tmp) && echo 'copied $(LINK_TOKEN) to $@'; \
	else \
		(cd $(BF2142_DIR) && $(OPENSSL) rand -hex -out link-token.tmp 32) && echo 'made $@'; \
	fi
	@chmod 0400 $@.tmp && mv $@.tmp $@
