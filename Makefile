build-linux:
	GOOS=linux GOARCH=arm GOARM=7 go build -o music-indexer

