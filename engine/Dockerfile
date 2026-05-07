FROM golang:1.20-alpine
WORKDIR /app

# Copy the module files
COPY go.mod go.sum* ./
RUN go mod download

# Copy the source code
COPY *.go ./

# Generate the missing go.sum entries based on the imported code
RUN go mod tidy

# Build the binary
RUN go build -o engine .

CMD ["./engine"]