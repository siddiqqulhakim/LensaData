"""Snowflake metadata extractor facade for LensaData ingestion.

Reads physical metadata from INFORMATION_SCHEMA (tables/columns), GET_DDL,
SHOW PRIMARY/IMPORTED KEYS, object tags, governance policies, grants, semantic
views, sample data/queries, DQ scores, and Internal Marketplace listings, plus
table/column lineage (DDL, OBJECT_DEPENDENCIES, CORE.GET_LINEAGE, QUERY_HISTORY,
ACCESS_HISTORY), streaming chunked lowercase-FQN batches to the Control Plane
API through the ``metadata.lensadata_snowflake`` facet.

Credentials are stored encrypted at rest by the control plane
(``services.secrets_enc``) and delivered decrypted in-memory inside
``connection_config`` per request. Supported auth types: ``password`` and
``key_pair`` (inline or base64-encoded RSA PEM private key with optional
passphrase).

Implementation is modularized under :mod:`metadata_worker.snowflake`; this
module re-exports all public and internal symbols for backward compatibility.
"""

from __future__ import annotations

from .snowflake import *  # noqa: F401, F403
from .snowflake import __all__
