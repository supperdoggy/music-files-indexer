build-linux:
	GOOS=linux GOARCH=amd64 go build -o music-indexer

deploy:
	scp music-indexer root@music-services:/root/
