from ..base import BUCKET, BUCKET_KEYS, describe

DRIVER = describe("Any S3-compatible bucket", "Each turn, run and audit record is an object in a bucket.", keys=BUCKET_KEYS, config=BUCKET)
