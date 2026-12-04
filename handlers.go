package main

func HandleHome(req *Request) *Response {
	return &Response{
		Status: 200,
		Body:   []byte("Welcome to the Tiny HTTP Server!\n"),
	}
}

func HandleHello(req *Request) *Response {
	return &Response{
		Status: 200,
		Body:   []byte("Hello, World!\n"),
	}
}

func HandleEcho(req *Request) *Response {
	return &Response{
		Status: 200,
		Body:   req.Body,
	}
}