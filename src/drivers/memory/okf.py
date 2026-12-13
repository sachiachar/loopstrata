from ..base import BUCKET, BUCKET_KEYS, describe

# `most` is how many memories a user may have: `recall` goes through them all, by words and tags, with no index and no embeddings.
DRIVER = describe("Open Knowledge Format, in a bucket", "Each memory is a markdown file. Needs only a bucket.", keys=BUCKET_KEYS, config=BUCKET, most=1000)
